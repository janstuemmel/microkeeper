package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func TestSessionText(t *testing.T) {
	now := time.Now()
	changed := now.Add(-90 * time.Minute)
	spec := &msb.SandboxInspectionSpec{
		Labels:    map[string]string{"app": "microkeeper", environmentLabel: "node", deleteAfterLabel: "24h0m0s"},
		Lifecycle: map[string]any{"max_duration_secs": 28800.0, "idle_timeout_secs": 1800.0},
	}
	old := &msb.SandboxInspectionSpec{Labels: vmLabel} // without the other labels
	for name, test := range map[string]struct {
		status msb.SandboxStatus
		spec   *msb.SandboxInspectionSpec
		want   string
	}{
		"running": {msb.SandboxStatusRunning, spec, "environment: node\nstate: running for 1h30m\n" +
			"stops: in 6h30m at the latest, or when unused for 30m\nrunning jobs: 2\nfiles: deleted when stopped for 24h"},
		"stopped": {msb.SandboxStatusStopped, spec, "environment: node\nstate: stopped for 1h30m, starts with the next command\n" +
			"files: deleted in 22h30m unless it is started"},
		"old session": {msb.SandboxStatusCrashed, old, "state: stopped for 1h30m, starts with the next command\n" +
			"files: deleted in 166h30m unless it is started"},
	} {
		got, err := sessionText(&msb.SandboxInfo{Status: test.status, UpdatedAt: &changed}, test.spec, 2, now)
		if err != nil || got != test.want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}

	// Without labels nobody knows how long to keep the files, so do not guess.
	if _, err := readDeleteAfter(nil); err == nil {
		t.Error("missing labels were accepted")
	}
}

func TestStatus(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	ctx := t.Context()
	key := create(t, s)
	if _, err := s.StartJob(ctx, key, "sleep 100"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Status(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"environment: test\n", "state: running for ", "stops: in 8h at the latest, or when unused for 30m\n",
		"running jobs: 1\n", "stopped for 168h"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in %q", want, got)
		}
	}

	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if err := vm.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Status(ctx, key); err != nil || !strings.Contains(got, "state: stopped for ") || !strings.Contains(got, "deleted in 168h ") {
		t.Errorf("got %q, %v", got, err)
	}
	if status, err := vm.Status(ctx); err != nil || !isStopped(status) {
		t.Errorf("asking started the VM: %v, %v", status, err)
	}
	if _, err := s.Status(ctx, "wrong"); !errors.Is(err, errUnknownSession) {
		t.Errorf("got %v", err)
	}
}
