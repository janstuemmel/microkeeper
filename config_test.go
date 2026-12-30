package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testToken = "0123456789abcdef0123456789abcdef"

// load writes the config and a few secret files to a directory and loads it.
func load(t *testing.T, config string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"config.yaml": config,
		"token":       testToken + "\n",
		"short":       "hunter2",
		"other":       "hunter3",
		"empty":       "\n",
		"two-lines":   "hunter2\nX-Injected: yes",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return loadConfig(filepath.Join(dir, "config.yaml"))
}

func TestDefaults(t *testing.T) {
	c, err := load(t, "token_file: token\nenvironments: {node: {image: node}}")
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:8080" || c.token.reveal() != testToken || c.MaxRunning != 10 || c.MaxSessions != 50 {
		t.Errorf("unexpected config: %+v", c)
	}
	e := c.Environments["node"]
	if e.CPUs != 1 || e.Memory != 1024 || e.Disk != 4096 || e.IdleTimeout != 30*time.Minute ||
		e.MaxDuration != 8*time.Hour || e.DeleteAfter != 168*time.Hour {
		t.Errorf("unexpected environment: %+v", e)
	}
	if e.Network.Internet || len(e.Network.Allow) != 0 {
		t.Error("network must be off by default")
	}
}

func TestExampleConfig(t *testing.T) {
	data, err := os.ReadFile("example/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// The real tokens are not in git, so use the ones from this test.
	config := strings.ReplaceAll(string(data), "secrets/", "")
	for _, name := range []string{"demo_token", "github_token", "npm_token"} {
		config = strings.ReplaceAll(config, "file: "+name, "file: short")
	}
	if _, err := load(t, config); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidConfig(t *testing.T) {
	const env = "\nenvironments: {node: {image: node}}"
	const auth = "token_file: token\n"
	tests := map[string]struct{ config, want string }{
		"empty file":         {"", "EOF"},
		"unknown field":      {auth + "max_runing: 3" + env, "max_runing"},
		"unknown env field":  {auth + "environments: {node: {image: node, netwrok: {}}}", "netwrok"},
		"second document":    {auth + env + "\n---\nauth: none", "one YAML document"},
		"no environments":    {auth, "at least one"},
		"no image":           {auth + "environments: {node: }", "image is required"},
		"bad env name":       {auth + "environments: {No_de: {image: node}}", "name may only"},
		"listen all":         {auth + `listen: ":8080"` + env, "listen"},
		"session limit":      {auth + "max_sessions: 5" + env, "max_sessions"},
		"no token":           {env, "token_file is required"},
		"missing token":      {"token_file: nope" + env, "no such file"},
		"empty token":        {"token_file: empty" + env, "is empty"},
		"short token":        {"token_file: short" + env, "at least 32"},
		"unknown auth":       {"auth: no" + env, "auth"},
		"none without hosts": {"auth: none" + env, "allowed_hosts is required"},
		"none with token":    {"auth: none\nallowed_hosts: [localhost]\n" + auth + env, "cannot be combined"},
		"allowed host port":  {"auth: none\nallowed_hosts: [\"localhost:8080\"]" + env, "without port"},
		"any allowed host":   {"auth: none\nallowed_hosts: [\"*\"]" + env, "without port"},
		"size without unit":  {auth + "environments: {node: {image: node, memory: 512}}", "invalid size"},
		"zero size":          {auth + "environments: {node: {image: node, memory: 0g}}", "invalid size"},
		"negative time":      {auth + "environments: {node: {image: node, idle_timeout: -5m}}", "whole seconds"},
		"allow and internet": {auth + "environments: {node: {image: node, network: {allow: [a.de], internet: true}}}", "either"},
		"group as host":      {auth + "environments: {node: {image: node, network: {allow: [private]}}}", "domain name"},
		"any host":           {auth + `environments: {node: {image: node, network: {allow: ["*"]}}}`, "domain name"},
		"address as host":    {auth + "environments: {node: {image: node, network: {allow: [10.0.0.1]}}}", "domain name"},
		"network as host":    {auth + "environments: {node: {image: node, network: {allow: [10.0.0.0/8]}}}", "domain name"},
		"no default":         {auth + "environments: {node: {image: node, secrets: {NOPE: }}}", "no default"},
		"own secret, no host": {auth + "environments: {node: {image: node, secrets: {KEY: {file: short}}}}",
			"at least one host"},
		"own secret, no file": {auth + "environments: {node: {image: node, secrets: {KEY: {allow: [a.de]}}}}",
			"file is required"},
		"default without hosts": {auth + "secrets: {KEY: {file: short, allow: [a.de]}}\n" +
			"environments: {node: {image: node, secrets: {KEY: {allow: []}}}}", "at least one host"},
		"secret any host":  {auth + "secrets: {KEY: {file: short}}" + env, "at least one host"},
		"secret two lines": {auth + "secrets: {KEY: {file: two-lines, allow: [a.de]}}" + env, "single line"},
		"secret name":      {auth + "secrets: {my-key: {file: short, allow: [a.de]}}" + env, "environment variable"},
		"secret not reachable": {auth + "secrets: {KEY: {file: short, allow: [a.de]}}\n" +
			"environments: {node: {image: node, secrets: {KEY: }, network: {allow: [b.de]}}}", "does not allow"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, test.config)
			if err == nil {
				t.Fatal("config was accepted")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("got %q, want it to mention %q", err, test.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error contains a secret: %q", err)
			}
		})
	}
}

func TestSecretsPerEnvironment(t *testing.T) {
	c, err := load(t, `
token_file: token
secrets:
  KEY: {file: short, allow: [a.de]}
environments:
  none: {image: node}
  default: {image: node, network: {internet: true}, secrets: {KEY: }}
  file: {image: node, network: {internet: true}, secrets: {KEY: {file: other}}}
  hosts: {image: node, network: {internet: true}, secrets: {KEY: {allow: [b.de]}}}
  own: {image: node, network: {internet: true}, secrets: {OWN: {file: other, allow: [c.de]}}}
`)
	if err != nil {
		t.Fatal(err)
	}
	for environment, want := range map[string]string{
		"none":    "",
		"default": "KEY=hunter2 for [a.de]",
		"file":    "KEY=hunter3 for [a.de]",
		"hosts":   "KEY=hunter2 for [b.de]",
		"own":     "OWN=hunter3 for [c.de]",
	} {
		var got string
		for name, s := range c.Environments[environment].Secrets {
			got += fmt.Sprintf("%s=%s for %v", name, s.value.reveal(), s.Allow)
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", environment, got, want)
		}
	}
	if s := c.Secrets["KEY"]; s.value.reveal() != "hunter2" || s.Allow[0] != "a.de" {
		t.Error("an environment changed the default")
	}
}

func TestSecretsAreNotPrinted(t *testing.T) {
	c, err := load(t, "token_file: token\nsecrets: {KEY: {file: short, allow: [a.de]}}\nenvironments: {node: {image: node}}")
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(format, *c) + fmt.Sprintf(format, *c.Secrets["KEY"])
		if strings.Contains(out, testToken) || strings.Contains(out, "hunter2") {
			t.Errorf("%s prints a secret: %s", format, out)
		}
	}
}
