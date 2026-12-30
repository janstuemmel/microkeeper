package main

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCutMiddle(t *testing.T) {
	if got, dropped := cutMiddle([]byte("abcdefg"), 4); string(got) != "abfg" || dropped != 3 {
		t.Errorf("got %q, %d", got, dropped)
	}
	if got, dropped := cutMiddle([]byte("abcd"), 4); string(got) != "abcd" || dropped != 0 {
		t.Errorf("got %q, %d", got, dropped)
	}
	for d, want := range map[time.Duration]string{
		8 * time.Hour: "8h", 90 * time.Minute: "1h30m", 10 * time.Second: "10s", 0: "0s", 10 * time.Minute: "10m",
	} {
		if got := durationText(d); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestExecText(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	key := create(t, s)
	run := func(command string) string {
		t.Helper()
		result, err := s.Exec(t.Context(), key, command)
		if err != nil {
			t.Fatal(err)
		}
		return s.execText(t.Context(), key, result)
	}
	if got := run("echo a; exit 3"); got != "a\n[exit code 3]" {
		t.Errorf("got %q", got)
	}
	saved := regexp.MustCompile(`KB left out, saved output: (/tmp/exec-\w+\.log)\]\n`)

	var want bytes.Buffer
	for i := range 20000 {
		fmt.Fprintln(&want, i+1)
	}
	got := run("seq 1 20000; exit 4")
	match := saved.FindStringSubmatch(got)
	if match == nil || len(got) > maxExecText+200 || !strings.HasPrefix(got, "1\n2\n") || !strings.HasSuffix(got, "\n20000\n[exit code 4]") {
		t.Fatalf("got %d bytes: %.50q", len(got), got)
	}
	if data, err := s.ReadFile(t.Context(), key, match[1]); err != nil || !bytes.Equal(data, want.Bytes()) {
		t.Errorf("saved %d bytes, %v", len(data), err)
	}

	// Of very long output, the middle is missing in the file too.
	match = saved.FindStringSubmatch(run("seq 1 1000000"))
	if match == nil {
		t.Fatal("output was not saved")
	}
	data, err := s.ReadFile(t.Context(), key, match[1])
	if err != nil || !bytes.HasPrefix(data, []byte("1\n2\n")) || !bytes.HasSuffix(data, []byte("\n1000000\n")) ||
		!bytes.Contains(data, []byte("KB dropped here ...]\n")) {
		t.Errorf("saved %d bytes, %v", len(data), err)
	}

	// Without a place for the file there is still a result.
	if got := run("rm -rf /tmp; touch /tmp; seq 1 20000"); !strings.Contains(got, "write the output to a file") {
		t.Errorf("got %.50q", got)
	}
}
