package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// Labels that a VM gets when it is created. Like its other settings, they do
// not change when the config does.
const (
	environmentLabel = "environment"
	deleteAfterLabel = "delete_after"
)

// Status describes a session without starting its VM or counting as use.
func (s *Sessions) Status(ctx context.Context, key string) (string, error) {
	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		return "", err
	}
	defer vm.Close()
	info, err := vm.Info(ctx)
	if err != nil {
		return "", err
	}
	config, err := vm.Config(ctx)
	if err != nil {
		return "", err
	}
	jobs, err := vm.ListJobs(ctx, msb.WithJobLimit(maxJobList)) // only active ones
	if err != nil {
		return "", jobError(err)
	}
	return sessionText(info, &config.Spec, len(jobs.Items), time.Now())
}

func sessionText(info *msb.SandboxInfo, spec *msb.SandboxInspectionSpec, jobs int, now time.Time) (string, error) {
	deleteAfter, err := readDeleteAfter(spec.Labels)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if name := spec.Labels[environmentLabel]; name != "" {
		fmt.Fprintf(&b, "environment: %s\n", name)
	}
	// The state last changed when the VM was started or stopped.
	var passed time.Duration
	if info.UpdatedAt != nil {
		passed = now.Sub(*info.UpdatedAt)
	}
	switch {
	case info.Status == msb.SandboxStatusRunning:
		fmt.Fprintf(&b, "state: running for %s\n", roughly(passed))
		if limit := seconds(spec.Lifecycle["max_duration_secs"]); limit > 0 {
			fmt.Fprintf(&b, "stops: in %s at the latest", roughly(limit-passed))
			if idle := seconds(spec.Lifecycle["idle_timeout_secs"]); idle > 0 {
				fmt.Fprintf(&b, ", or when unused for %s", roughly(idle))
			}
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "running jobs: %d\n", jobs)
		fmt.Fprintf(&b, "files: deleted when stopped for %s", roughly(deleteAfter))
	case isStopped(info.Status):
		fmt.Fprintf(&b, "state: stopped for %s, starts with the next command\n", roughly(passed))
		fmt.Fprintf(&b, "files: deleted in %s unless it is started", roughly(deleteAfter-passed))
	default:
		fmt.Fprintf(&b, "state: %s", info.Status)
	}
	return b.String(), nil
}

// readDeleteAfter returns how long a stopped VM is kept.
func readDeleteAfter(labels map[string]string) (time.Duration, error) {
	if labels["app"] != vmLabel["app"] {
		return 0, errors.New("the labels of the VM are not available")
	}
	label, ok := labels[deleteAfterLabel]
	if !ok {
		return defaultDeleteAfter, nil // from before the label existed
	}
	d, err := time.ParseDuration(label)
	if err != nil {
		return 0, fmt.Errorf("label %s: %w", deleteAfterLabel, err)
	}
	return d, nil
}

// seconds converts a number from JSON, or returns 0 if it is something else.
func seconds(value any) time.Duration {
	n, _ := value.(float64)
	return time.Duration(n) * time.Second
}

// roughly leaves out the seconds of long durations.
func roughly(d time.Duration) string {
	if d = max(d, 0); d >= time.Hour {
		d = d.Round(time.Minute)
	}
	return durationText(d)
}
