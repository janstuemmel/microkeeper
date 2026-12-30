// microkeeper gives every chat its own microVM.
//
// Step 2: load the config and run a single command in one of its environments.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func main() {
	log.SetFlags(0)
	configPath := flag.String("config", "config.yaml", "path of the config file")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: microkeeper [-config file] [environment command]")
		flag.PrintDefaults()
	}
	flag.Parse()

	config, err := loadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}

	switch flag.NArg() {
	case 0:
		fmt.Println("config is valid")
	case 2:
		code, err := runOnce(config, flag.Arg(0), flag.Arg(1))
		if err != nil {
			log.Fatal(err)
		}
		os.Exit(code)
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// runOnce starts a VM, runs one shell command in it and deletes the VM.
func runOnce(c *Config, name, command string) (code int, err error) {
	e, ok := c.Environments[name]
	if !ok {
		return 0, fmt.Errorf("unknown environment %q", name)
	}
	// Ctrl+C cancels the context, so the VM is still deleted.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Downloads the microsandbox runtime unless it is already there.
	if _, err := msb.EnsureRuntime(ctx, msb.RuntimeConfig{}, msb.InstallOptions{}); err != nil {
		return 0, fmt.Errorf("install runtime: %w", err)
	}
	vm, err := msb.CreateSandbox(ctx, fmt.Sprintf("microkeeper-once-%d", os.Getpid()), vmOptions(c, e)...)
	if err != nil {
		return 0, fmt.Errorf("create VM: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if e := vm.Destroy(ctx, msb.WithDestroyForce()); e != nil && err == nil {
			err = fmt.Errorf("delete VM: %w", e)
		}
		vm.Close()
	}()

	out, err := vm.Shell(ctx, command)
	if err != nil {
		return 0, err
	}
	os.Stdout.Write(out.StdoutBytes())
	os.Stderr.Write(out.StderrBytes())
	return out.ExitCode(), nil
}
