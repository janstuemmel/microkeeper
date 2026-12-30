package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// deleteAfterLabel stores delete_after in the VM when it is created. Like the
// other settings, it does not change for existing sessions.
const deleteAfterLabel = "delete_after"

// Maintain looks after the VMs until ctx ends: it keeps those with running jobs
// awake and deletes those that were not used for a long time.
func (s *Sessions) Maintain(ctx context.Context) {
	interval := time.Minute
	for _, e := range s.config.Environments {
		interval = min(interval, e.IdleTimeout/3)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.maintainOnce(ctx); err != nil && ctx.Err() == nil {
			log.Printf("maintain VMs: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Sessions) maintainOnce(ctx context.Context) error {
	vms, err := listVMs(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, info := range vms {
		var err error
		switch {
		case info.Status == msb.SandboxStatusRunning:
			err = touchIfBusy(ctx, info.Name)
		case isStopped(info.Status):
			err = s.deleteIfExpired(ctx, info.Name)
		}
		if err != nil && !errors.Is(err, errUnknownSession) { // deleted meanwhile
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// touchIfBusy resets the idle timer of a VM with running jobs. microsandbox
// only counts commands and output as use, so it would cut off a silent job.
// max_duration still applies.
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

// deleteIfExpired deletes a VM that has been stopped for longer than its
// delete_after.
func (s *Sessions) deleteIfExpired(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()

	// A stopped VM is only started with this lock. So it cannot come back into
	// use between the check and the deletion.
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := getVM(ctx, name)
	if err != nil {
		return err
	}
	defer vm.Close()
	info, err := vm.Info(ctx)
	if err != nil {
		return err
	}
	if !isStopped(info.Status) || info.UpdatedAt == nil {
		return nil
	}
	config, err := vm.Config(ctx)
	if err != nil {
		return err
	}
	labels := config.Spec.Labels
	if labels["app"] != vmLabel["app"] {
		return fmt.Errorf("labels of %s are not available", name) // better keep it
	}
	deleteAfter := defaultDeleteAfter // for VMs from before the label existed
	if label, ok := labels[deleteAfterLabel]; ok {
		if deleteAfter, err = time.ParseDuration(label); err != nil {
			return fmt.Errorf("label of %s: %w", name, err)
		}
	}
	stopped := time.Since(*info.UpdatedAt)
	if stopped < deleteAfter {
		return nil
	}
	if err := vm.Destroy(ctx); err != nil {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	log.Printf("deleted %s, it was stopped for %s", name, durationText(stopped))
	return nil
}
