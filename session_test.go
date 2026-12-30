package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// These tests start real VMs. They need KVM and a directory of their own:
//
//	mkdir -m 700 ~/.microkeeper-test
//	MSB_HOME=~/.microkeeper-test MSB_SECRET_STORE=file go test ./...
func testSessions(t *testing.T, maxRunning, maxSessions int, e Environment) *Sessions {
	t.Helper()
	if filepath.Base(os.Getenv("MSB_HOME")) != ".microkeeper-test" {
		t.Skip("MSB_HOME is not a .microkeeper-test directory")
	}
	e.Image = "docker.io/library/alpine:3.23"
	c := &Config{
		MaxRunning:   maxRunning,
		MaxSessions:  maxSessions,
		Environments: map[string]*Environment{"test": &e},
	}
	if err := c.checkEnvironment("test", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := msb.EnsureRuntime(t.Context(), msb.RuntimeConfig{}, msb.InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { deleteAll(t) })
	deleteAll(t) // leftovers of an aborted run would count towards the limits
	return newSessions(c)
}

func deleteAll(t *testing.T) {
	t.Helper()
	vms, err := listVMs(context.Background())
	if err != nil {
		t.Error(err)
	}
	for _, vm := range vms {
		if err := destroy(vm.Name); err != nil {
			t.Error(err)
		}
	}
}

func create(t *testing.T, s *Sessions) string {
	t.Helper()
	key, err := s.Create(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func execOK(t *testing.T, s *Sessions, key, command string) string {
	t.Helper()
	result, err := s.Exec(t.Context(), key, command)
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("%s: exit code %d: %s", command, result.ExitCode, result.Output)
	}
	return strings.TrimSpace(string(result.Output))
}

func status(t *testing.T, key string) msb.SandboxStatus {
	t.Helper()
	vm, err := getVM(t.Context(), vmName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	status, err := vm.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func stop(t *testing.T, key string) {
	t.Helper()
	vm, err := getVM(t.Context(), vmName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if err := vm.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionsAreSeparate(t *testing.T) {
	s := testSessions(t, 5, 5, Environment{})
	a, b := create(t, s), create(t, s)
	execOK(t, s, a, "echo from-a > /root/file")
	if out := execOK(t, s, b, "ls /root"); out != "" {
		t.Errorf("session b sees files of session a: %s", out)
	}
	if out := execOK(t, s, a, "cat /root/file"); out != "from-a" {
		t.Errorf("got %q", out)
	}

	// Neither the name of the VM nor a deleted key gives access.
	if err := s.Delete(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "wrong", vmName(b), a} {
		if _, err := s.Exec(t.Context(), key, "true"); !errors.Is(err, errUnknownSession) {
			t.Errorf("key %q: got %v", key, err)
		}
	}
	if err := s.Delete(t.Context(), a); !errors.Is(err, errUnknownSession) {
		t.Errorf("deleting twice: got %v", err)
	}
}

func TestIdleVMStopsAndWakes(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{IdleTimeout: 3 * time.Second})
	key := create(t, s)
	execOK(t, s, key, "echo kept > /root/file")
	execOK(t, s, key, "sleep 8") // a running command keeps the VM awake
	if got := status(t, key); got != msb.SandboxStatusRunning {
		t.Fatalf("VM is %s after a long command", got)
	}
	for began := time.Now(); !isStopped(status(t, key)); time.Sleep(200 * time.Millisecond) {
		if time.Since(began) > 40*time.Second {
			t.Fatal("idle VM did not stop")
		}
	}

	// Several calls at once must start the VM only once and all succeed.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			result, err := s.Exec(t.Context(), key, "cat /root/file /proc/sys/kernel/random/boot_id")
			if err != nil || !strings.HasPrefix(string(result.Output), "kept\n") {
				t.Errorf("got %+v, %v", result, err)
			}
		})
	}
	wg.Wait()
}

func TestStoppingAndCrashedVMsWake(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	key := create(t, s)
	vm, err := getVM(t.Context(), vmName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if err := vm.RequestDrain(t.Context()); err != nil {
		t.Fatal(err)
	}
	execOK(t, s, key, "true")
	if err := vm.Kill(t.Context()); err != nil {
		t.Fatal(err)
	}
	execOK(t, s, key, "true")
}

func TestLimits(t *testing.T) {
	s := testSessions(t, 2, 3, Environment{})

	// Many at once: exactly max_running may succeed.
	var mu sync.Mutex
	var keys []string
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			key, err := s.Create(t.Context(), "test")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				keys = append(keys, key)
			} else if !errors.Is(err, errTooManyRunning) {
				t.Errorf("got %v", err)
			}
		})
	}
	wg.Wait()
	if len(keys) != 2 {
		t.Fatalf("%d VMs were created, want 2", len(keys))
	}

	// A stopped VM makes room for another one, but then cannot wake up.
	stop(t, keys[0])
	keys = append(keys, create(t, s))
	if _, err := s.Exec(t.Context(), keys[0], "true"); !errors.Is(err, errTooManyRunning) {
		t.Errorf("waking above max_running: got %v", err)
	}
	stop(t, keys[1])
	if _, err := s.Create(t.Context(), "test"); !errors.Is(err, errTooManySessions) {
		t.Errorf("creating above max_sessions: got %v", err)
	}
	execOK(t, s, keys[0], "true")
}

func TestFailedCreateLeavesNothing(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	s.config.Environments["test"].Image = "docker.io/library/alpine:does-not-exist"
	if _, err := s.Create(t.Context(), "test"); err == nil {
		t.Fatal("no error")
	}
	if vms, err := listVMs(t.Context()); err != nil || len(vms) != 0 || len(s.creating) != 0 {
		t.Errorf("left behind: %v, %v, %v", vms, s.creating, err)
	}
}

func TestOutput(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{})
	key := create(t, s)
	result, err := s.Exec(t.Context(), key, "echo out; echo err >&2; exit 7")
	if err != nil {
		t.Fatal(err)
	}
	if out := string(result.Output); result.ExitCode != 7 || !strings.Contains(out, "out\n") || !strings.Contains(out, "err\n") {
		t.Errorf("got %+v", result)
	}
	result, err = s.Exec(t.Context(), key, "yes | head -c 20000000")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Output) != maxExecOutput || result.Dropped != 20000000-maxExecOutput {
		t.Errorf("got %d bytes, dropped: %d", len(result.Output), result.Dropped)
	}

	// Giving up on a command also ends it in the VM.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := s.Exec(ctx, key, "sleep 4242; true"); err == nil {
		t.Error("no error after the deadline")
	}
	time.Sleep(time.Second)
	if out := execOK(t, s, key, "ps | grep '[s]leep 4242' || true"); out != "" {
		t.Errorf("command is still running: %s", out)
	}
}

func TestDNSOnlyResolvesAllowedHosts(t *testing.T) {
	s := testSessions(t, 1, 1, Environment{Network: Network{Allow: []string{"registry.npmjs.org"}}})
	key := create(t, s)
	execOK(t, s, key, "wget -qO /dev/null https://registry.npmjs.org/is-odd")
	for _, name := range []string{"example.com", "data.registry.npmjs.org"} {
		if result, err := s.Exec(t.Context(), key, "nslookup "+name); err != nil || result.ExitCode == 0 {
			t.Errorf("%s was resolved: %+v, %v", name, result, err)
		}
	}
}
