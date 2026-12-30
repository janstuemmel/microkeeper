package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

const (
	wakeTimeout    = time.Minute     // for starting a stopped VM
	commandTimeout = 2 * time.Minute // for a single command
	cleanupTimeout = 30 * time.Second
)

// userError is an error whose text may be shown to the chat. Other errors can
// contain details about the host.
type userError string

func (e userError) Error() string { return string(e) }

const (
	// The same answer for wrong, deleted and expired keys.
	errUnknownSession  = userError("unknown or expired session, create a new one")
	errTooManySessions = userError("too many sessions, delete one or try again later")
	errTooManyRunning  = userError("too many VMs are running, try again later")
)

// vmLabel marks our VMs, so that others on the same host are left alone.
var vmLabel = map[string]string{"app": "microkeeper"}

// Sessions gives out VMs. A session is a VM whose name is the hash of a random
// key. Only the chat that created the session knows the key: it is not stored
// anywhere, and the list of VMs does not reveal it. microsandbox keeps all
// state, so sessions survive a restart of microkeeper.
type Sessions struct {
	config *Config

	// mu is held while the limits are checked and a stopped VM is started.
	// Creating a VM can take long because of the image download, so that
	// happens without the lock and the VM is counted through creating.
	mu       sync.Mutex
	creating map[string]bool
}

func newSessions(c *Config) *Sessions {
	return &Sessions{config: c, creating: map[string]bool{}}
}

// vmName returns the name of the VM that belongs to a session key.
func vmName(key string) string {
	hash := sha256.Sum256([]byte(key))
	return "mk-" + hex.EncodeToString(hash[:])
}

// Create starts a new VM and returns the key of its session.
func (s *Sessions) Create(ctx context.Context, environment string) (key string, err error) {
	e, ok := s.config.Environments[environment]
	if !ok {
		return "", userError(fmt.Sprintf("unknown environment %q", environment))
	}
	key = rand.Text() // 26 characters, at least 128 bits
	name := vmName(key)

	if err := s.reserve(ctx, name); err != nil {
		return "", err
	}
	defer s.release(name)

	vm, err := msb.CreateSandbox(ctx, name, vmOptions(environment, e)...)
	if err != nil {
		// Nobody will ever know this key, so do not leave anything behind.
		return "", errors.Join(fmt.Errorf("create VM: %w", err), destroy(name))
	}
	vm.Close() // only the handle, the VM is detached and keeps running
	return key, nil
}

// reserve checks the limits for a new VM and counts it from now on.
func (s *Sessions) reserve(ctx context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	total, running, err := s.count(ctx)
	if err != nil {
		return err
	}
	if total >= s.config.MaxSessions {
		return errTooManySessions
	}
	if running >= s.config.MaxRunning {
		return errTooManyRunning
	}
	s.creating[name] = true
	return nil
}

func (s *Sessions) release(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.creating, name)
}

// count returns the number of VMs, and how many of them use memory.
// The caller holds mu.
func (s *Sessions) count(ctx context.Context) (total, running int, err error) {
	vms, err := listVMs(ctx)
	if err != nil {
		return 0, 0, err
	}
	total, running = len(s.creating), len(s.creating)
	for _, vm := range vms {
		if s.creating[vm.Name] {
			continue // already counted
		}
		total++
		if !isStopped(vm.Status) {
			running++
		}
	}
	return total, running, nil
}

// Result is the outcome of a command.
type Result struct {
	Output   []byte // stdout and stderr as they arrived
	Dropped  int    // bytes missing in the middle of Output
	ExitCode int
}

// Exec runs a shell command in the VM of a session and starts the VM if needed.
func (s *Sessions) Exec(ctx context.Context, key, command string) (*Result, error) {
	return s.run(ctx, key, maxExecOutput, func(ctx context.Context, vm *msb.Sandbox) (*msb.ExecHandle, error) {
		return vm.ShellStream(ctx, command)
	})
}

// run starts a process in the VM of a session and waits for its end. It keeps
// the first and last bytes of the output, up to an even limit in total, because
// a VM could send any amount.
func (s *Sessions) run(ctx context.Context, key string, limit int,
	start func(context.Context, *msb.Sandbox) (*msb.ExecHandle, error)) (*Result, error) {
	vm, err := s.wake(ctx, vmName(key))
	if err != nil {
		return nil, err
	}
	defer vm.Close()

	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	process, err := start(ctx, vm)
	if err != nil {
		return nil, err
	}
	defer process.Close()

	result := &Result{}
	cut := func() {
		var dropped int
		result.Output, dropped = cutMiddle(result.Output, limit)
		result.Dropped += dropped
	}
	for {
		event, err := process.Recv(ctx)
		if err != nil {
			killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			if errors.Is(err, context.DeadlineExceeded) {
				err = userError(fmt.Sprintf("command was killed after %s", commandTimeout))
			}
			return nil, errors.Join(err, process.Kill(killCtx))
		}
		switch event.Kind {
		case msb.ExecEventStdout, msb.ExecEventStderr:
			result.Output = append(result.Output, event.Data...)
			if len(result.Output) > 2*limit { // not every time, it copies
				cut()
			}
		case msb.ExecEventExited:
			result.ExitCode = event.ExitCode
		case msb.ExecEventFailed:
			return nil, userError("command did not start: " + event.Failure.Message)
		case msb.ExecEventDone:
			cut()
			return result, nil
		}
	}
}

// Delete removes a session with all its files.
func (s *Sessions) Delete(ctx context.Context, key string) error {
	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		return err
	}
	defer vm.Close()
	return vm.Destroy(ctx, msb.WithDestroyForce())
}

// wake returns a running VM whose idle timer was just reset.
func (s *Sessions) wake(ctx context.Context, name string) (*msb.Sandbox, error) {
	ctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	for {
		vm, err := getVM(ctx, name)
		if err != nil {
			return nil, err
		}
		status, err := vm.Status(ctx)
		if err == nil && status == msb.SandboxStatusRunning {
			if _, err = vm.Touch(ctx); err == nil {
				return vm, nil
			}
		}
		vm.Close()
		if err == nil && isStopped(status) {
			if err := s.start(ctx, name); err != nil {
				return nil, err
			}
			continue
		}
		// The VM is just starting or stopping, look again in a moment.
		select {
		case <-ctx.Done():
			return nil, errors.Join(fmt.Errorf("VM is not ready, status %q", status), err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// start boots a stopped VM, unless another call did that in the meantime.
func (s *Sessions) start(ctx context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := getVM(ctx, name)
	if err != nil {
		return err
	}
	defer vm.Close()
	status, err := vm.Status(ctx)
	if err != nil || !isStopped(status) {
		return err
	}
	_, running, err := s.count(ctx)
	if err != nil {
		return err
	}
	if running >= s.config.MaxRunning {
		return errTooManyRunning
	}
	started, err := msb.StartSandboxDetached(ctx, name)
	if err != nil {
		return fmt.Errorf("start VM: %w", err)
	}
	return started.Close()
}

func isStopped(status msb.SandboxStatus) bool {
	return status == msb.SandboxStatusStopped || status == msb.SandboxStatusCrashed
}

func getVM(ctx context.Context, name string) (*msb.Sandbox, error) {
	vm, err := msb.GetSandbox(ctx, name)
	if msb.IsKind(err, msb.ErrSandboxNotFound) {
		return nil, errUnknownSession
	}
	return vm, err
}

// destroy deletes a VM by name. It is fine if the VM does not exist.
func destroy(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	vm, err := getVM(ctx, name)
	if errors.Is(err, errUnknownSession) {
		return nil
	}
	if err != nil {
		return err
	}
	defer vm.Close()
	return vm.Destroy(ctx, msb.WithDestroyForce())
}

// listVMs returns the state of all VMs that belong to microkeeper.
func listVMs(ctx context.Context) ([]*msb.SandboxInfo, error) {
	var vms []*msb.SandboxInfo
	options := []msb.SandboxListOption{msb.WithListLabels(vmLabel)}
	for {
		page, err := msb.ListSandboxesWith(ctx, options...)
		if err != nil {
			return nil, fmt.Errorf("list VMs: %w", err)
		}
		for _, vm := range page.Sandboxes {
			info, err := vm.Info(ctx)
			vm.Close()
			if msb.IsKind(err, msb.ErrSandboxNotFound) {
				continue // deleted since the list was made
			}
			if err != nil {
				return nil, fmt.Errorf("list VMs: %w", err)
			}
			vms = append(vms, info)
		}
		if page.NextCursor == nil {
			return vms, nil
		}
		options = []msb.SandboxListOption{msb.WithListLabels(vmLabel), msb.WithListCursor(*page.NextCursor)}
	}
}
