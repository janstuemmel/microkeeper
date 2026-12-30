package main

import (
	"context"
	"strings"
	"testing"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func TestJobText(t *testing.T) {
	start, end, code := int64(0), int64(192_000), 1
	exited := &msb.JobInfo{State: msb.JobStateExited, ExitCode: &code, StartedAt: &start, FinishedAt: &end}
	running := &msb.JobInfo{State: msb.JobStateRunning, StartedAt: &start}
	now := time.UnixMilli(3_600_000)
	for want, got := range map[string]string{
		"[exit code 1] after 3m12s, 9 bytes of output\nlast line: b":      statusText(exited, &jobOutput{[]byte("a\r\nb\r\n \n\n"), true}, now),
		"[running] after 1h, 0 bytes of output":                           statusText(running, &jobOutput{nil, true}, now),
		"[running] after 1h, more than 7 bytes of output\nlast line: 90%": statusText(running, &jobOutput{[]byte("10%\r90%"), false}, now),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	abc := &jobOutput{[]byte("a\nb\nc\n"), true}
	for name, test := range map[string]struct {
		output     *jobOutput
		head, tail int
		want       string // an error if it starts with "!"
	}{
		"default":       {abc, 0, 0, "a\nb\nc\n"},
		"head":          {abc, 2, 0, "a\nb\n[1 more lines]\n"},
		"tail":          {abc, 0, 1, "[2 earlier lines]\nc\n"},
		"nothing":       {&jobOutput{nil, true}, 0, 0, ""},
		"both":          {abc, 1, 1, "!either head or tail"},
		"negative":      {abc, 0, -1, "!either head or tail"},
		"head is gone":  {&jobOutput{[]byte("c\n"), false}, 1, 0, "!beginning is gone"},
		"progress bar":  {&jobOutput{[]byte("1%\r2%\r3%\nok"), true}, 0, 0, "3%\nok\n"},
		"tail too long": {&jobOutput{[]byte(strings.Repeat("x", maxJobText) + "\nend\n"), true}, 0, 0, "[1 earlier lines]\nend\n"},
		"head too long": {&jobOutput{[]byte("start\n" + strings.Repeat("x", maxJobText)), true}, 9, 0, "start\n[1 more lines]\n"},
	} {
		got, err := test.output.lines(test.head, test.tail)
		if want, ok := strings.CutPrefix(test.want, "!"); ok {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got error %v, want %q", name, err, want)
			}
		} else if err != nil || got != test.want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	long := &jobOutput{[]byte(strings.Repeat("x", 1<<20)), true}
	for _, head := range []int{0, 1} {
		if got, err := long.lines(head, 0); err != nil || len(got) > maxJobText+100 {
			t.Errorf("one long line: got %d bytes, %v", len(got), err)
		}
	}
}

func TestJobs(t *testing.T) {
	s := testSessions(t, 2, 2, Environment{})
	ctx := t.Context()
	create := func() string {
		key, err := s.Create(ctx, "test")
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	key, other := create(), create()
	start := func(command string) string {
		t.Helper()
		id, err := s.StartJob(ctx, key, command)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	check := func(id string, wait time.Duration, want string) {
		t.Helper()
		if _, err := s.JobStatus(ctx, key, id, wait); err != nil {
			t.Error(err)
		}
		if got, err := s.JobOutput(ctx, key, id, 0, 0); err != nil || got != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}

	done := start("echo a; echo b >&2; sleep 1; echo c; exit 3")
	check(done, time.Minute, "a\nb\nc\n[exit code 3]")

	began := time.Now()
	server := start("sleep 300 & sleep 300")
	check(server, time.Second, "[running]")
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("waited %s", d)
	}
	if list, err := s.ListJobs(ctx, key); err != nil || !strings.Contains(list, done+` [exit code 3] after 1s "echo a;`) ||
		!strings.Contains(list, server+" [running]") {
		t.Errorf("got %q, %v", list, err)
	}
	if text, err := s.KillJob(ctx, key, server); err != nil || text != "the job was killed" {
		t.Errorf("got %q, %v", text, err)
	}
	check(server, 0, "[killed]")
	if text, err := s.KillJob(ctx, key, done); err != nil || !strings.Contains(text, "already ended") {
		t.Errorf("got %q, %v", text, err)
	}
	if result, err := s.Exec(ctx, key, "pgrep sleep"); err != nil || result.ExitCode != 1 {
		t.Errorf("processes are left: %v, %v", result, err)
	}

	// Other sessions cannot see the job.
	for _, id := range []string{done, "nonsense"} {
		if _, err := s.JobOutput(ctx, other, id, 0, 0); err == nil || !strings.Contains(err.Error(), "unknown job") {
			t.Errorf("got %v", err)
		}
	}
	if list, err := s.ListJobs(ctx, other); err != nil || list != "no jobs" {
		t.Errorf("got %q, %v", list, err)
	}

	// Only the end of a long output is kept.
	chatty := start("seq 1 400000")
	if got, err := s.JobStatus(ctx, key, chatty, time.Minute); err != nil || !strings.Contains(got, "more than") ||
		!strings.HasSuffix(got, "last line: 400000") {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := s.JobOutput(ctx, key, chatty, 1, 0); err == nil {
		t.Error("the beginning should be gone")
	}

	// Output stays readable while the VM is stopped.
	cut := start("echo started; sleep 300")
	check(cut, time.Second, "started\n[running]")
	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if err := vm.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	check(done, 0, "a\nb\nc\n[exit code 3]")
	check(cut, 0, "started\n[lost, the VM was stopped before the job ended]")
	if status, err := vm.Status(ctx); err != nil || !isStopped(status) {
		t.Errorf("reading started the VM: %v, %v", status, err)
	}
}

func TestJobKeepsVMAwake(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{IdleTimeout: 3 * time.Second})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go s.KeepJobsAwake(ctx)
	key, err := s.Create(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.StartJob(ctx, key, "sleep 12; echo done")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.JobStatus(ctx, key, id, 30*time.Second); err != nil ||
		!strings.HasPrefix(got, "[exit code 0]") || !strings.HasSuffix(got, "last line: done") {
		t.Fatalf("got %q, %v", got, err)
	}
	// Afterwards it is unused again.
	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	for range 15 {
		if status, err := vm.Status(ctx); err == nil && isStopped(status) {
			return
		}
		time.Sleep(time.Second)
	}
	t.Error("the VM was not stopped after the job")
}
