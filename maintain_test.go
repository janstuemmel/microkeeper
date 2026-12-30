package main

import (
	"errors"
	"testing"
	"time"
)

func TestDeleteAfter(t *testing.T) {
	const deleteAfter = 4 * time.Second
	s := testSessions(t, 3, 3, Environment{DeleteAfter: deleteAfter})
	ctx := t.Context()
	unused, used, running := create(t, s), create(t, s), create(t, s)
	stop := func(key string) {
		t.Helper()
		vm, err := getVM(ctx, vmName(key))
		if err != nil {
			t.Fatal(err)
		}
		defer vm.Close()
		if err := vm.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(key string) bool {
		t.Helper()
		vm, err := getVM(ctx, vmName(key))
		if errors.Is(err, errUnknownSession) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		vm.Close()
		return true
	}
	maintain := func() {
		t.Helper()
		if err := s.maintainOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// The time counts from the stop, not from the creation.
	time.Sleep(deleteAfter)
	stop(unused)
	stop(used)
	maintain()
	if !exists(unused) || !exists(used) {
		t.Fatal("deleted right after the stop")
	}

	// Looking at a VM is no use, a command is.
	for range 3 {
		time.Sleep(deleteAfter / 4)
		maintain()
	}
	execOK(t, s, used, "true")
	stop(used)
	time.Sleep(deleteAfter/4 + time.Second)
	maintain()
	if exists(unused) {
		t.Error("the unused VM was not deleted")
	}
	if !exists(used) {
		t.Error("a VM was deleted although it was used again")
	}
	if !exists(running) {
		t.Error("a running VM was deleted")
	}
	if _, err := s.Exec(ctx, unused, "true"); !errors.Is(err, errUnknownSession) {
		t.Errorf("got %v", err)
	}
}
