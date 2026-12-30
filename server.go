package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxRequestBody = 4 << 20

const instructions = `microkeeper gives you a private Linux microVM.

Call session_create once and keep the session key it returns. Pass that key to
every other call. Nobody else has it, and it cannot be recovered when lost.
Files stay until the session is deleted or expires. An unused VM is stopped,
which ends its processes, and starts again on the next call. Background jobs
keep it running for a limited time.
Call session_delete when the VM is no longer needed.`

type createInput struct {
	Environment string `json:"environment" jsonschema:"name of the environment"`
}

type execInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
	Command    string `json:"command" jsonschema:"shell command. cd and export only last for this one command"`
	Background bool   `json:"background,omitempty" jsonschema:"return a job_id at once instead of waiting for the end"`
}

type jobStatusInput struct {
	SessionKey  string `json:"session_key" jsonschema:"key returned by session_create"`
	JobID       string `json:"job_id,omitempty" jsonschema:"leave out to list all jobs"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"wait up to this long for the job to end, at most 120"`
}

type jobOutputInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
	JobID      string `json:"job_id"`
	Head       int    `json:"head,omitempty" jsonschema:"show the first lines"`
	Tail       int    `json:"tail,omitempty" jsonschema:"show the last lines, default 100"`
}

type jobKillInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
	JobID      string `json:"job_id"`
}

type readInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
	Path       string `json:"path" jsonschema:"absolute, or relative to the directory exec starts in"`
	Offset     int    `json:"offset,omitempty" jsonschema:"first line to read, default 1"`
	Limit      int    `json:"limit,omitempty" jsonschema:"number of lines, default 1000"`
}

type writeInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
	Path       string `json:"path" jsonschema:"absolute, or relative to the directory exec starts in"`
	Content    string `json:"content" jsonschema:"the whole new content"`
}

type editInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
	Path       string `json:"path" jsonschema:"absolute, or relative to the directory exec starts in"`
	OldText    string `json:"old_text" jsonschema:"exact text to replace, without line numbers. Must occur only once unless replace_all is set"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all,omitempty" jsonschema:"replace every occurrence"`
}

type statusInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
}

type deleteInput struct {
	SessionKey string `json:"session_key" jsonschema:"key returned by session_create"`
}

func newMCPServer(s *Sessions) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "microkeeper", Version: "0.1.0"},
		&mcp.ServerOptions{Instructions: instructions})
	yes, no := true, false

	addTool(server, &mcp.Tool{
		Name:        "session_create",
		Description: "Start a new microVM and get the key of its session.\n\n" + describeEnvironments(s.config),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no},
	}, func(ctx context.Context, in createInput) (string, error) {
		key, err := s.Create(ctx, in.Environment)
		if err != nil {
			return "", err
		}
		return "session_key: " + key, nil
	})

	addTool(server, &mcp.Tool{
		Name:        "session_status",
		Description: "Show whether the VM of a session is running, when it is stopped and when its files are deleted.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, in statusInput) (string, error) {
		return s.Status(ctx, in.SessionKey)
	})

	addTool(server, &mcp.Tool{
		Name: "exec",
		Description: fmt.Sprintf("Run a shell command in the VM of a session. Returns stdout, stderr and the exit code. "+
			"Long output is shortened and saved to a file in the VM. "+
			"Commands are killed after %s. Use background for longer ones and for servers, "+
			"and redirect their output to a file if there is much of it.", commandTimeout),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &yes},
	}, func(ctx context.Context, in execInput) (string, error) {
		if in.Background {
			id, err := s.StartJob(ctx, in.SessionKey, in.Command)
			if err != nil {
				return "", err
			}
			return "job_id: " + id, nil
		}
		result, err := s.Exec(ctx, in.SessionKey, in.Command)
		if err != nil {
			return "", err
		}
		return s.execText(ctx, in.SessionKey, result), nil
	})

	addTool(server, &mcp.Tool{
		Name: "job_status",
		Description: "Show the state and the last line of output of a background job, or list all jobs of a session. " +
			"Can wait for the end of a job.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, in jobStatusInput) (string, error) {
		if in.JobID == "" {
			return s.ListJobs(ctx, in.SessionKey)
		}
		wait := time.Duration(min(max(in.WaitSeconds, 0), 120)) * time.Second
		return s.JobStatus(ctx, in.SessionKey, in.JobID, wait)
	})

	addTool(server, &mcp.Tool{
		Name:        "job_output",
		Description: "Show the first or last lines a background job has written. Use job_status to follow a job.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, in jobOutputInput) (string, error) {
		return s.JobOutput(ctx, in.SessionKey, in.JobID, in.Head, in.Tail)
	})

	addTool(server, &mcp.Tool{
		Name:        "job_kill",
		Description: "End a background job and the processes it started.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, in jobKillInput) (string, error) {
		return s.KillJob(ctx, in.SessionKey, in.JobID)
	})

	addTool(server, &mcp.Tool{
		Name:        "read_file",
		Description: "Read a text file. Every line starts with its number and a tab, which are not part of the file.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, in readInput) (string, error) {
		data, err := s.ReadFile(ctx, in.SessionKey, in.Path)
		if err != nil {
			return "", err
		}
		return numberLines(data, in.Offset, in.Limit)
	})

	addTool(server, &mcp.Tool{
		Name:        "write_file",
		Description: "Create or overwrite a file. Missing directories are created. Use edit_file for small changes.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, in writeInput) (string, error) {
		if err := s.WriteFile(ctx, in.SessionKey, in.Path, []byte(in.Content)); err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %d bytes to %s", len(in.Content), in.Path), nil
	})

	addTool(server, &mcp.Tool{
		Name:        "edit_file",
		Description: "Replace an exact text in a file.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &no},
	}, func(ctx context.Context, in editInput) (string, error) {
		n, err := s.EditFile(ctx, in.SessionKey, in.Path, in.OldText, in.NewText, in.ReplaceAll)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("replaced %d occurrence(s) in %s", n, in.Path), nil
	})

	addTool(server, &mcp.Tool{
		Name:        "session_delete",
		Description: "Delete a session and its VM with all files. This cannot be undone.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &no},
	}, func(ctx context.Context, in deleteInput) (string, error) {
		if err := s.Delete(ctx, in.SessionKey); err != nil {
			return "", err
		}
		return "session deleted", nil
	})
	return server
}

// addTool registers a tool that returns plain text. Clients only see errors
// that are meant for them, everything else goes to the log.
func addTool[In any](server *mcp.Server, tool *mcp.Tool, handle func(context.Context, In) (string, error)) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		text, err := handle(ctx, in)
		if err != nil {
			var public userError
			if !errors.As(err, &public) {
				log.Printf("%s: %v", tool.Name, err)
				public = "internal error, details are in the server log"
			}
			return nil, nil, public
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
}

func describeEnvironments(c *Config) string {
	var b strings.Builder
	b.WriteString("Environments:\n")
	for _, name := range slices.Sorted(maps.Keys(c.Environments)) {
		e := c.Environments[name]
		fmt.Fprintf(&b, "- %s: %s\n", name, e.Description)
		switch {
		case e.Network.Internet:
			b.WriteString("  network: internet\n")
		case len(e.Network.Allow) > 0:
			fmt.Fprintf(&b, "  network: only HTTPS to %s\n", strings.Join(e.Network.Allow, ", "))
		default:
			b.WriteString("  network: none\n")
		}
		fmt.Fprintf(&b, "  time: the VM is stopped %s after its start, which ends all jobs. "+
			"Files are deleted when it was not used for %s\n", durationText(e.MaxDuration), durationText(e.DeleteAfter))
		for _, name := range slices.Sorted(maps.Keys(e.Secrets)) {
			fmt.Fprintf(&b, "  secret: $%s holds a placeholder. Send it in a request header, "+
				"it is replaced by the real value for %s\n", name, strings.Join(e.Secrets[name].Allow, ", "))
		}
	}
	return b.String()
}

// newHandler serves MCP on /mcp. A request has to pass all checks in this
// order: Host header, not sent by a foreign website, token.
func newHandler(c *Config, s *Sessions) http.Handler {
	server := newMCPServer(s)
	handler := http.Handler(mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless:           true, // our sessions do not depend on the connection
			JSONResponse:        true,
			MaxRequestBodyBytes: maxRequestBody,
			// It would reject the public host name of a proxy on the same
			// machine. checkHost and the token protect us instead.
			DisableLocalhostProtection: true,
		}))
	if c.Auth == "token" {
		handler = checkToken(c.token, handler)
	}
	handler = http.NewCrossOriginProtection().Handler(handler)
	if len(c.AllowedHosts) > 0 {
		handler = checkHost(c.AllowedHosts, handler)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", handler)
	return mux
}

func checkToken(token secretValue, next http.Handler) http.Handler {
	// Comparing hashes takes the same time for every wrong token.
	want := sha256.Sum256([]byte("Bearer " + token.reveal()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkHost stops websites that point their own domain at our address (DNS
// rebinding). It is no login: other programs can send any Host header.
func checkHost(allowed []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !slices.Contains(allowed, strings.ToLower(host)) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
