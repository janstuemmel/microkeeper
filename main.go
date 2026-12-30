// microkeeper is an MCP server that gives every chat its own microVM.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path of the config file")
	checkOnly := flag.Bool("check", false, "check the config and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}

	config, err := loadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	if *checkOnly {
		fmt.Println("config is valid")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, config); err != nil {
		log.Fatal(err)
	}
}

// serve runs the server until ctx ends. VMs keep running after that.
func serve(ctx context.Context, c *Config) error {
	// Downloads the microsandbox runtime unless it is already there.
	if _, err := msb.EnsureRuntime(ctx, msb.RuntimeConfig{}, msb.InstallOptions{}); err != nil {
		return fmt.Errorf("install runtime: %w", err)
	}
	sessions := newSessions(c)
	go sessions.KeepJobsAwake(ctx)
	server := &http.Server{
		Addr:              c.Listen,
		Handler:           newHandler(c, sessions),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		log.Print("stopping")
		// Requests that are still running after this time are cut off.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			server.Close()
		}
	}()
	log.Printf("listening on http://%s/mcp, auth: %s", c.Listen, c.Auth)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
