package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestNumberLines(t *testing.T) {
	for name, test := range map[string]struct {
		data          string
		offset, limit int
		want          string // an error if it starts with "!"
	}{
		"all":         {"a\nb\n", 0, 0, "     1\ta\n     2\tb\n"},
		"no line end": {"a", 0, 0, "     1\ta\n"},
		"part":        {"a\nb\nc\n", 2, 1, "     2\tb\n[1 more lines, continue with offset 3]"},
		"empty":       {"", 0, 0, "[the file is empty]"},
		"after end":   {"a\n", 2, 0, "!only has 1 lines"},
		"negative":    {"a\n", -1, 0, "!must be positive"},
		"binary":      {"a\x00b", 0, 0, "!binary"},
		"long line":   {strings.Repeat("x", maxReadText+1), 0, 0, "!too long"},
	} {
		got, err := numberLines([]byte(test.data), test.offset, test.limit)
		if want, ok := strings.CutPrefix(test.want, "!"); ok {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got error %v, want %q", name, err, want)
			}
		} else if err != nil || got != test.want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

func TestFiles(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	ctx := t.Context()
	key, err := s.Create(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(command string) string {
		t.Helper()
		result, err := s.Exec(ctx, key, command)
		if err != nil {
			t.Fatal(err)
		}
		return string(result.Output)
	}

	// Neither path nor content is interpreted by a shell.
	largest := bytes.Repeat([]byte("0123456789abcde\n"), maxFile/16)
	for path, content := range map[string][]byte{
		"plain":                            []byte("text\n"),
		"/tmp/new/dir/file":                {},
		"-n":                               []byte("dash"),
		"it's $(touch /tmp/hacked) `x` \"": []byte("$HOME `id` '\"\\ \x00\xff no line end"),
		"largest":                          largest,
	} {
		if err := s.WriteFile(ctx, key, path, content); err != nil {
			t.Errorf("write %q: %v", path, err)
		}
		if got, err := s.ReadFile(ctx, key, path); err != nil || !bytes.Equal(got, content) {
			t.Errorf("read %q: got %d bytes, %v", path, len(got), err)
		}
	}
	if got := exec("ls /tmp/hacked 2>/dev/null; cat plain"); got != "text\n" {
		t.Errorf("got %q", got)
	}

	// Overwriting keeps the mode and follows links.
	exec("echo old > script; chmod 750 script; ln -s script link")
	if err := s.WriteFile(ctx, key, "link", []byte("a b a\n")); err != nil {
		t.Error(err)
	}
	if got := exec("stat -c %a script; test -L link && cat script"); got != "750\na b a\n" {
		t.Errorf("got %q", got)
	}

	for name, test := range map[string]struct {
		run  func() error
		want string
	}{
		"missing":   {func() error { _, err := s.ReadFile(ctx, key, "nope"); return err }, "nope: no such file"},
		"directory": {func() error { _, err := s.ReadFile(ctx, key, "/tmp"); return err }, "not a regular file"},
		"device":    {func() error { _, err := s.ReadFile(ctx, key, "/dev/zero"); return err }, "not a regular file"},
		"no path":   {func() error { _, err := s.ReadFile(ctx, key, ""); return err }, "path is empty"},
		"too large": {func() error {
			exec("echo >> largest")
			_, err := s.ReadFile(ctx, key, "largest")
			return err
		}, "is larger than"},
		"write large":  {func() error { return s.WriteFile(ctx, key, "x", make([]byte, maxFile+1)) }, "is larger than"},
		"write to dir": {func() error { return s.WriteFile(ctx, key, "/tmp", nil) }, "/tmp: "},
		"ambiguous":    {func() error { _, err := s.EditFile(ctx, key, "script", "a", "c", false); return err }, "occurs 2 times"},
		"not found":    {func() error { _, err := s.EditFile(ctx, key, "script", "z", "c", false); return err }, "not found"},
		"no change":    {func() error { _, err := s.EditFile(ctx, key, "script", "a", "a", false); return err }, "must not be"},
		"wrong key":    {func() error { return s.WriteFile(ctx, "wrong", "x", nil) }, string(errUnknownSession)},
	} {
		err := test.run()
		if _, public := err.(userError); !public || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want %q", name, err, test.want)
		}
	}
	if n, err := s.EditFile(ctx, key, "script", "b", "$1", false); n != 1 || err != nil {
		t.Error(n, err)
	}
	if n, err := s.EditFile(ctx, key, "script", "a", "c", true); n != 2 || err != nil {
		t.Error(n, err)
	}
	if got := exec("cat script"); got != "c $1 c\n" {
		t.Errorf("got %q", got)
	}
}
