// microkeeper gives every chat its own microVM.
//
// Step 3: sessions. The commands are for trying them out until there is a server.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

const usage = `usage: microkeeper [-config file] [command]

commands:
  create <environment>   start a VM and print the session key
  exec <key> <command>   run a shell command in the session
  delete <key>           delete the session with all its files

Without a command only the config is checked.
`

func main() {
	log.SetFlags(0)
	configPath := flag.String("config", "config.yaml", "path of the config file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()

	config, err := loadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	if flag.NArg() == 0 {
		fmt.Println("config is valid")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, newSessions(config), flag.Args()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, s *Sessions, args []string) error {
	// Downloads the microsandbox runtime unless it is already there.
	if _, err := msb.EnsureRuntime(ctx, msb.RuntimeConfig{}, msb.InstallOptions{}); err != nil {
		return fmt.Errorf("install runtime: %w", err)
	}
	switch {
	case args[0] == "create" && len(args) == 2:
		key, err := s.Create(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Println(key)
		return nil
	case args[0] == "exec" && len(args) == 3:
		result, err := s.Exec(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		os.Stdout.Write(result.Output)
		if result.Truncated {
			fmt.Println("\n[output truncated]")
		}
		if result.ExitCode != 0 {
			return fmt.Errorf("[exit code %d]", result.ExitCode)
		}
		return nil
	case args[0] == "delete" && len(args) == 2:
		return s.Delete(ctx, args[1])
	}
	flag.Usage()
	return fmt.Errorf("invalid command")
}
