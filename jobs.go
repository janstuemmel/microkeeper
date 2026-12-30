package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

const (
	killTimeout = 3 * time.Second // to see that a killed job ended
	maxJobList  = 50
	defaultTail = 100 // lines

	// Puts stdout and stderr into one stream. Otherwise their order is lost.
	jobPrefix = "exec 2>&1\n"
)

// Background jobs belong to microsandbox: it keeps their state and the end of
// their output, even while the VM is stopped.

// StartJob runs a shell command that is not waited for and returns its ID.
func (s *Sessions) StartJob(ctx context.Context, key, command string) (string, error) {
	vm, err := s.wake(ctx, vmName(key))
	if err != nil {
		return "", err
	}
	defer vm.Close()
	job, err := vm.ExecDetached(ctx, "sh", []string{"-c", jobPrefix + command}, msb.WithExecStdinNull())
	if err != nil {
		return "", jobError(err)
	}
	defer job.Close()
	return job.ID(), nil
}

// JobStatus describes a job in two lines. It waits up to the given time for the
// job to end.
func (s *Sessions) JobStatus(ctx context.Context, key, id string, wait time.Duration) (string, error) {
	job, err := openJob(ctx, key, id)
	if err != nil {
		return "", err
	}
	defer job.Close()
	if wait > 0 {
		if err := waitForJob(ctx, job, min(wait, commandTimeout)); err != nil {
			return "", err
		}
	}
	info, output, err := readJob(ctx, job)
	if err != nil {
		return "", err
	}
	return statusText(info, output, time.Now()), nil
}

// JobOutput returns the first or last lines of the output of a job.
func (s *Sessions) JobOutput(ctx context.Context, key, id string, head, tail int) (string, error) {
	job, err := openJob(ctx, key, id)
	if err != nil {
		return "", err
	}
	defer job.Close()
	info, output, err := readJob(ctx, job)
	if err != nil {
		return "", err
	}
	text, err := output.lines(head, tail)
	if err != nil {
		return "", err
	}
	return text + describeState(info), nil
}

// jobOutput is what microsandbox still has of the output of a job.
type jobOutput struct {
	data     []byte
	complete bool // false if the beginning is gone
}

func readJob(ctx context.Context, job *msb.Job) (*msb.JobInfo, *jobOutput, error) {
	// In this order, so that the output of a finished job is complete.
	info, err := job.Inspect(ctx)
	if err != nil {
		return nil, nil, jobError(err)
	}
	logs, err := job.Logs(ctx, msb.JobLogOptions{})
	if err != nil {
		return nil, nil, jobError(err)
	}
	// The pieces of output are numbered: job_...:1, job_...:2 and so on.
	output := &jobOutput{complete: len(logs) == 0 || strings.HasSuffix(logs[0].Cursor, ":1")}
	for _, entry := range logs {
		output.data = append(output.data, entry.Data...)
	}
	return info, output, nil
}

// split returns the lines as a terminal would show them: of a progress bar that
// overwrites its line, only the last state is left.
func (o *jobOutput) split() []string {
	text := strings.TrimSuffix(validText(o.data), "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		lines[i] = line[strings.LastIndexByte(line, '\r')+1:]
	}
	return lines
}

func (o *jobOutput) lines(head, tail int) (string, error) {
	if head < 0 || tail < 0 || head > 0 && tail > 0 {
		return "", userError("use either head or tail, with a positive number of lines")
	}
	if head > 0 && !o.complete {
		return "", userError(fmt.Sprintf("the beginning is gone, only the last %s are kept. "+
			"Next time redirect the output to a file", sizeText(len(o.data))))
	}
	all := o.split()
	if head > 0 {
		text := strings.Join(all[:min(head, len(all))], "\n")
		if len(text) > maxJobText {
			text = validText(wholeLines([]byte(text[:maxJobText]), false))
		}
		text = endLine(text)
		if left := len(all) - strings.Count(text, "\n"); left > 0 {
			text += fmt.Sprintf("[%d more lines]\n", left)
		}
		return text, nil
	}
	setDefault(&tail, defaultTail)
	text := strings.Join(all[len(all)-min(tail, len(all)):], "\n")
	if len(text) > maxJobText {
		text = validText(wholeLines([]byte(text[len(text)-maxJobText:]), true))
	}
	text = endLine(text)
	if left := len(all) - strings.Count(text, "\n"); left > 0 {
		text = fmt.Sprintf("[%d earlier lines]\n", left) + text
	}
	return text, nil
}

func statusText(info *msb.JobInfo, output *jobOutput, now time.Time) string {
	size := sizeText(len(output.data))
	if !output.complete {
		size = "more than " + size
	}
	text := fmt.Sprintf("%s%s, %s of output", describeState(info), runTime(info, now), size)
	lines := output.split()
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return text + "\nlast line: " + shorten(line, maxLastLine)
		}
	}
	return text
}

// runTime returns for example " after 3m12s", or nothing if it is not known.
func runTime(info *msb.JobInfo, now time.Time) string {
	if info.StartedAt == nil {
		return ""
	}
	end := now
	if info.FinishedAt != nil {
		end = time.UnixMilli(*info.FinishedAt)
	} else if !isActive(info) {
		return ""
	}
	return " after " + durationText(max(0, end.Sub(time.UnixMilli(*info.StartedAt))))
}

func shorten(text string, limit int) string {
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "..."
	}
	return text
}

// KillJob ends a job and the processes it started.
func (s *Sessions) KillJob(ctx context.Context, key, id string) (string, error) {
	job, err := openJob(ctx, key, id)
	if err != nil {
		return "", err
	}
	defer job.Close()
	info, err := job.Inspect(ctx)
	if err != nil {
		return "", jobError(err)
	}
	if !isActive(info) {
		return "the job had already ended", nil
	}
	if err := job.Kill(ctx); err != nil {
		return "", jobError(err)
	}
	if err := waitForJob(ctx, job, killTimeout); err != nil {
		return "", err
	}
	if info, err = job.Inspect(ctx); err != nil {
		return "", jobError(err)
	}
	if isActive(info) {
		return "the job was killed, but a process that it moved to the background is still running", nil
	}
	return "the job was killed", nil
}

// ListJobs describes the latest jobs of a session.
func (s *Sessions) ListJobs(ctx context.Context, key string) (string, error) {
	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		return "", err
	}
	defer vm.Close()
	page, err := vm.ListJobs(ctx, msb.WithAllJobs(), msb.WithJobLimit(maxJobList))
	if err != nil {
		return "", jobError(err)
	}
	if len(page.Items) == 0 {
		return "no jobs", nil
	}
	var b strings.Builder
	for _, info := range page.Items {
		command := strings.TrimPrefix(info.Command[len(info.Command)-1], jobPrefix)
		fmt.Fprintf(&b, "%s %s%s %q\n", info.ID, describeState(&info), runTime(&info, time.Now()), shorten(command, 100))
	}
	return b.String(), nil
}

// openJob does not start a stopped VM, its jobs can be read anyway.
func openJob(ctx context.Context, key, id string) (*msb.Job, error) {
	vm, err := getVM(ctx, vmName(key))
	if err != nil {
		return nil, err
	}
	defer vm.Close()
	job, err := vm.GetJob(ctx, id)
	return job, jobError(err)
}

// waitForJob returns when the job ended or the time is over.
func waitForJob(ctx context.Context, job *msb.Job, timeout time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := job.Wait(waitCtx)
	var lost *msb.JobError
	if waitCtx.Err() != nil || errors.As(err, &lost) {
		return ctx.Err() // the state of the job tells the rest
	}
	return err
}

func jobError(err error) error {
	var e *msb.JobError
	if errors.As(err, &e) {
		switch e.Code {
		case "invalid_id", "job_not_found":
			return userError("unknown job, leave out job_id to list all jobs")
		case "resource_limit":
			return userError("too many jobs are running in this VM, kill one first")
		}
	}
	return err
}

func isActive(info *msb.JobInfo) bool {
	return info.State == msb.JobStateStarting || info.State == msb.JobStateRunning
}

func describeState(info *msb.JobInfo) string {
	switch {
	case isActive(info):
		return "[running]"
	case info.State == msb.JobStateLost:
		return "[lost, the VM was stopped before the job ended]"
	case info.Failure != nil:
		return "[did not start: " + info.Failure.Message + "]"
	case info.ExitCode == nil:
		return "[" + string(info.State) + "]"
	case *info.ExitCode < 0:
		return "[killed]"
	}
	return fmt.Sprintf("[exit code %d]", *info.ExitCode)
}

// KeepJobsAwake prevents that VMs with running jobs are stopped as unused until
// ctx ends. microsandbox only counts commands and output as use, so a silent
// job would be cut off. max_duration still applies.
func (s *Sessions) KeepJobsAwake(ctx context.Context) {
	interval := time.Minute
	for _, e := range s.config.Environments {
		interval = min(interval, e.IdleTimeout/3)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := touchBusyVMs(ctx); err != nil && ctx.Err() == nil {
			log.Printf("keep jobs awake: %v", err)
		}
	}
}

func touchBusyVMs(ctx context.Context) error {
	vms, err := listVMs(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, info := range vms {
		if info.Status != msb.SandboxStatusRunning {
			continue
		}
		if err := touchIfBusy(ctx, info.Name); err != nil && !errors.Is(err, errUnknownSession) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func touchIfBusy(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	vm, err := getVM(ctx, name)
	if err != nil {
		return err
	}
	defer vm.Close()
	page, err := vm.ListJobs(ctx, msb.WithJobLimit(1)) // only active ones
	if err != nil || len(page.Items) == 0 {
		return err
	}
	_, err = vm.Touch(ctx)
	return err
}
