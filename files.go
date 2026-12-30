package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

const (
	maxFile      = 1 << 20 // bytes, for larger files there is exec
	defaultLines = 1000
)

// The file functions run small shell scripts. microsandbox has its own file
// API, but that works as root and starts relative paths at /: it would ignore
// permissions, and the user of the image could not change the files afterwards.
// The path is an argument and the content is stdin, so nothing needs quoting.
const (
	readScript = `
if [ ! -e "$1" ]; then echo "no such file"; exit 1; fi
if [ ! -f "$1" ]; then echo "not a regular file"; exit 1; fi
head -c "$2" < "$1"`

	// Writing to the existing file keeps its owner, mode and links.
	writeScript = `mkdir -p -- "$(dirname -- "$1")" && cat > "$1"`
)

// ReadFile returns the content of a file in the VM of a session.
func (s *Sessions) ReadFile(ctx context.Context, key, path string) ([]byte, error) {
	data, err := s.script(ctx, key, readScript, path, nil, fmt.Sprint(maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFile {
		return nil, userError(fmt.Sprintf("%s is larger than %d KB, use exec with sed, head or grep", path, maxFile>>10))
	}
	return data, nil
}

// WriteFile creates or overwrites a file and creates missing directories.
func (s *Sessions) WriteFile(ctx context.Context, key, path string, data []byte) error {
	if len(data) > maxFile {
		return userError(fmt.Sprintf("content is larger than %d KB", maxFile>>10))
	}
	_, err := s.script(ctx, key, writeScript, path, data)
	return err
}

// EditFile replaces an exact text and returns how often it was replaced.
func (s *Sessions) EditFile(ctx context.Context, key, path, old, new string, all bool) (int, error) {
	if old == "" || old == new {
		return 0, userError("old_text must not be empty or equal to new_text")
	}
	data, err := s.ReadFile(ctx, key, path)
	if err != nil {
		return 0, err
	}
	n := bytes.Count(data, []byte(old))
	if n == 0 {
		return 0, userError("old_text was not found in " + path)
	}
	if n > 1 && !all {
		return 0, userError(fmt.Sprintf("old_text occurs %d times in %s, add more context or set replace_all", n, path))
	}
	return n, s.WriteFile(ctx, key, path, bytes.ReplaceAll(data, []byte(old), []byte(new)))
}

// script runs a shell script with path as $1 and returns its output. If the
// script fails, the output explains why.
func (s *Sessions) script(ctx context.Context, key, script, path string, stdin []byte, args ...string) ([]byte, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, userError("path is empty or invalid")
	}
	args = append([]string{"-c", script, "sh", path}, args...)
	result, err := s.run(ctx, key, maxFile+1, func(ctx context.Context, vm *msb.Sandbox) (*msb.ExecHandle, error) {
		return vm.ExecStream(ctx, "sh", args, msb.WithExecStdinBytes(stdin))
	})
	if err != nil {
		return nil, err
	}
	if result.ExitCode != 0 {
		// Only the end: a failed read can start with a part of the file.
		text := strings.TrimSpace(string(result.Output))
		text = strings.ToValidUTF8(text[max(0, len(text)-500):], "")
		return nil, userError(fmt.Sprintf("%s: %s", path, text))
	}
	return result.Output, nil
}

// numberLines formats lines of a text file, starting at line offset.
func numberLines(data []byte, offset, limit int) (string, error) {
	if bytes.ContainsRune(data, 0) {
		return "", userError("this is a binary file, use exec to look at it")
	}
	if len(data) == 0 {
		return "[the file is empty]", nil
	}
	setDefault(&offset, 1)
	setDefault(&limit, defaultLines)
	if offset < 1 || limit < 1 {
		return "", userError("offset and limit must be positive")
	}
	lines := strings.Split(strings.TrimSuffix(strings.ToValidUTF8(string(data), "\uFFFD"), "\n"), "\n")
	if offset > len(lines) {
		return "", userError(fmt.Sprintf("the file only has %d lines", len(lines)))
	}
	var b strings.Builder
	next := offset - 1
	for ; next < len(lines) && limit > 0; next, limit = next+1, limit-1 {
		if b.Len()+len(lines[next]) > maxOutput {
			if b.Len() == 0 {
				return "", userError(fmt.Sprintf("line %d is too long, use exec with cut or head", offset))
			}
			break
		}
		fmt.Fprintf(&b, "%6d\t%s\n", next+1, lines[next])
	}
	if next < len(lines) {
		fmt.Fprintf(&b, "[%d more lines, continue with offset %d]", len(lines)-next, next+1)
	}
	return b.String(), nil
}
