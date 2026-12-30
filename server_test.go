package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func serverConfig() *Config {
	token := testToken
	return &Config{Auth: "token", token: secretValue{&token}, Environments: map[string]*Environment{
		"node": {Description: "Node.js", Network: Network{Allow: []string{"a.de"}}, Secrets: []string{"KEY"}},
	}, Secrets: map[string]*Secret{"KEY": {Allow: []string{"a.de"}, value: secretValue{&token}}}}
}

func TestAccess(t *testing.T) {
	withToken := serverConfig()
	withoutToken := serverConfig()
	withoutToken.Auth = "none"
	withoutToken.AllowedHosts = []string{"localhost", "box.example.com"}

	tests := map[string]struct {
		config *Config
		host   string
		header map[string]string
		want   int
	}{
		"token":              {withToken, "any", map[string]string{"Authorization": "Bearer " + testToken}, 200},
		"no token":           {withToken, "any", nil, 401},
		"wrong token":        {withToken, "any", map[string]string{"Authorization": "Bearer " + testToken + "x"}, 401},
		"token without type": {withToken, "any", map[string]string{"Authorization": testToken}, 401},
		"empty token":        {withToken, "any", map[string]string{"Authorization": "Bearer "}, 401},

		"allowed host":            {withoutToken, "localhost", nil, 200},
		"allowed host with port":  {withoutToken, "Box.example.com:8080", nil, 200},
		"rebound host":            {withoutToken, "evil.example", nil, 403},
		"host with allowed start": {withoutToken, "localhost.evil.example", nil, 403},
		"foreign website":         {withoutToken, "localhost", map[string]string{"Origin": "https://evil.example"}, 403},
		"foreign website, new browser": {withoutToken, "localhost", map[string]string{
			"Sec-Fetch-Site": "cross-site"}, 403},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			r.Host = test.host
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			for key, value := range test.header {
				r.Header.Set(key, value)
			}
			w := httptest.NewRecorder()
			newHandler(test.config, newSessions(test.config)).ServeHTTP(w, r)
			if w.Code != test.want {
				t.Fatalf("got %d, want %d: %s", w.Code, test.want, w.Body)
			}
			if listed := strings.Contains(w.Body.String(), "session_create"); listed != (test.want == 200) {
				t.Errorf("unexpected body: %s", w.Body)
			}
			if strings.Contains(w.Body.String(), testToken) {
				t.Error("the answer contains a secret")
			}
		})
	}
}

// addToken is an HTTP client that sends the token with every request.
type addToken struct{}

func (addToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+testToken)
	return http.DefaultTransport.RoundTrip(r)
}

func TestToolsWithRealVM(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	token := testToken
	s.config.Auth, s.config.token = "token", secretValue{&token}
	web := httptest.NewServer(newHandler(s.config, s))
	defer web.Close()

	// call uses a new connection every time, like a chat that comes back later.
	call := func(tool string, arguments map[string]any) (string, bool) {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		connection, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: web.URL + "/mcp", HTTPClient: &http.Client{Transport: addToken{}}, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer connection.Close()
		result, err := connection.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}

	text, _ := call("session_create", map[string]any{"environment": "test"})
	key, ok := strings.CutPrefix(text, "session_key: ")
	if !ok {
		t.Fatalf("got %q", text)
	}
	call("exec", map[string]any{"session_key": key, "command": "echo hello > file"})
	if text, failed := call("exec", map[string]any{"session_key": key, "command": "cat file; exit 3"}); failed || text != "hello\n[exit code 3]" {
		t.Errorf("got %q", text)
	}
	if text, failed := call("session_create", map[string]any{"environment": "test"}); !failed || text != string(errTooManySessions) {
		t.Errorf("above the limit: got %q", text)
	}
	if text, failed := call("session_delete", map[string]any{"session_key": key}); failed {
		t.Errorf("got %q", text)
	}
	if text, failed := call("exec", map[string]any{"session_key": key, "command": "true"}); !failed || text != string(errUnknownSession) {
		t.Errorf("deleted session: got %q", text)
	}

	// Details about the host stay in the log.
	s.config.Environments["test"].Image = "docker.io/library/alpine:does-not-exist"
	if text, failed := call("session_create", map[string]any{"environment": "test"}); !failed || !strings.HasPrefix(text, "internal error") {
		t.Errorf("got %q", text)
	}
}
