// microkeeper, step 1: check what we need from microsandbox before building on it.
//
// The program starts one microVM and verifies five assumptions. It is a
// throwaway test and will be replaced by the real server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

const (
	vmName      = "microkeeper-step1"
	image       = "docker.io/library/alpine:3.23"
	allowedHost = "postman-echo.com" // returns the request headers it received
	blockedHost = "example.com"
	idleTimeout = 5 * time.Second
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: microkeeper <secret file>")
	}
	if err := run(os.Args[1]); err != nil {
		log.Fatal("FAIL: ", err)
	}
	fmt.Println("all checks passed")
}

func run(secretFile string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	data, err := os.ReadFile(secretFile)
	if err != nil {
		return err
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" {
		return errors.New("secret file is empty")
	}

	// Downloads the microsandbox runtime into $MSB_HOME on the first run.
	if _, err := msb.EnsureRuntime(ctx, msb.RuntimeConfig{}, msb.InstallOptions{}); err != nil {
		return fmt.Errorf("install runtime: %w", err)
	}

	began := time.Now()
	vm, err := msb.CreateSandbox(ctx, vmName,
		msb.WithImage(image),
		msb.WithReplace(), // remove leftovers of an aborted run
		msb.WithCPUs(1),
		msb.WithMemory(512),
		msb.WithRootDisk(msb.RootDisk.Managed(1024)),
		msb.WithLabel("app", "microkeeper"),
		msb.WithIdleTimeout(idleTimeout),
		msb.WithNetwork(onlyHTTPS(allowedHost)),
		msb.WithSecrets(msb.Secret.Env("DEMO_TOKEN", secret, msb.SecretEnvOptions{
			Allow: []string{allowedHost},
		})),
	)
	if err != nil {
		return fmt.Errorf("create: %w", err)
	}
	defer cleanup(vm)
	fmt.Printf("vm created in %s\n", time.Since(began).Round(time.Millisecond))

	checks := []struct {
		name string
		run  func(context.Context, *msb.Sandbox, string) error
	}{
		{"commands run in a separate kernel", checkKernel},
		{"the VM never sees the secret, the allowed host does", checkSecret},
		{"other hosts are blocked", checkNetwork},
		{"an idle VM stops and records when", checkIdleStop},
		{"a stopped VM starts again with its files", checkRestart},
	}
	for _, c := range checks {
		if err := c.run(ctx, vm, secret); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		fmt.Println("ok:", c.name)
	}
	return nil
}

// onlyHTTPS denies everything except DNS and HTTPS to one host.
func onlyHTTPS(host string) *msb.NetworkConfig {
	return &msb.NetworkConfig{
		DefaultEgress:  msb.PolicyActionDeny,
		DefaultIngress: msb.PolicyActionDeny,
		Rules: []msb.PolicyRule{
			msb.Rule.AllowDNS(),
			{
				Action:      msb.PolicyActionAllow,
				Direction:   msb.PolicyDirectionEgress,
				Destination: host,
				Protocol:    msb.PolicyProtocolTCP,
				Port:        "443",
			},
		},
	}
}

func checkKernel(ctx context.Context, vm *msb.Sandbox, _ string) error {
	host, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return err
	}
	guest, err := shell(ctx, vm, "uname -r")
	if err != nil {
		return err
	}
	fmt.Printf("    host %s, vm %s\n", strings.TrimSpace(string(host)), guest)
	if guest == strings.TrimSpace(string(host)) {
		return errors.New("host and VM report the same kernel")
	}
	return nil
}

func checkSecret(ctx context.Context, vm *msb.Sandbox, secret string) error {
	env, err := shell(ctx, vm, "env")
	if err != nil {
		return err
	}
	if strings.Contains(env, secret) {
		return errors.New("the real secret is in the VM's environment")
	}
	placeholder, err := shell(ctx, vm, `echo "$DEMO_TOKEN"`)
	if err != nil {
		return err
	}
	fmt.Println("    in the VM:", placeholder)

	// The echo service returns our own header, so this one time the secret
	// comes back into the VM. That proves the replacement works.
	reply, err := shell(ctx, vm,
		`wget -qO- -T 15 --header "Authorization: Bearer $DEMO_TOKEN" https://`+allowedHost+`/headers`)
	if err != nil {
		return err
	}
	if !strings.Contains(reply, secret) {
		return fmt.Errorf("the allowed host did not receive the secret: %s", reply)
	}
	return nil
}

func checkNetwork(ctx context.Context, vm *msb.Sandbox, _ string) error {
	if out, err := shell(ctx, vm, "wget -qO- -T 5 https://"+blockedHost); err == nil {
		return fmt.Errorf("%s was reachable: %.80s", blockedHost, out)
	}
	return nil
}

func checkIdleStop(ctx context.Context, vm *msb.Sandbox, _ string) error {
	if _, err := shell(ctx, vm, "echo kept > /root/file && sync"); err != nil {
		return err
	}
	began := time.Now()
	for time.Since(began) < 45*time.Second {
		info, err := vm.Info(ctx)
		if err != nil {
			return err
		}
		if info.Status == msb.SandboxStatusStopped {
			if info.UpdatedAt == nil || info.UpdatedAt.Before(began.Add(-time.Second)) {
				return fmt.Errorf("stop time was not recorded: %v", info.UpdatedAt)
			}
			fmt.Printf("    stopped after %s, recorded %s ago\n",
				time.Since(began).Round(time.Second), time.Since(*info.UpdatedAt).Round(time.Second))
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("VM is still running after 45s")
}

func checkRestart(ctx context.Context, _ *msb.Sandbox, secret string) error {
	began := time.Now()
	vm, err := msb.StartSandbox(ctx, vmName)
	if err != nil {
		return err
	}
	defer vm.Close()
	content, err := shell(ctx, vm, "cat /root/file")
	if err != nil {
		return err
	}
	if content != "kept" {
		return fmt.Errorf("unexpected file content %q", content)
	}
	fmt.Printf("    started again in %s\n", time.Since(began).Round(time.Millisecond))

	// Secret and network rules must survive the restart as well.
	if err := checkSecret(ctx, vm, secret); err != nil {
		return err
	}
	return checkNetwork(ctx, vm, secret)
}

// shell runs a command in the VM and returns its trimmed output.
func shell(ctx context.Context, vm *msb.Sandbox, command string) (string, error) {
	out, err := vm.Shell(ctx, command, msb.WithExecTimeout(30*time.Second))
	if err != nil {
		return "", err
	}
	if !out.Success() {
		return "", fmt.Errorf("exit code %d: %s", out.ExitCode(), strings.TrimSpace(out.Stderr()))
	}
	return strings.TrimSpace(out.Stdout()), nil
}

func cleanup(vm *msb.Sandbox) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := vm.Destroy(ctx, msb.WithDestroyForce()); err != nil {
		log.Print("cleanup: ", err)
	}
	vm.Close()
}
