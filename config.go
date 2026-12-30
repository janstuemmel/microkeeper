package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config is the content of config.yaml. After loadConfig it is complete and
// valid: defaults are filled in and all files are read.
type Config struct {
	Listen       string   `yaml:"listen"`
	Auth         string   `yaml:"auth"` // "token" or "none"
	TokenFile    string   `yaml:"token_file"`
	AllowedHosts []string `yaml:"allowed_hosts"` // accepted Host headers

	MaxRunning  int `yaml:"max_running"`  // VMs running at the same time
	MaxSessions int `yaml:"max_sessions"` // including stopped VMs

	Environments map[string]*Environment `yaml:"environments"`
	Secrets      map[string]*Secret      `yaml:"secrets"` // defaults, environments have to ask for them

	token secretValue
}

// Environment describes the VMs a chat can ask for.
type Environment struct {
	Description string        `yaml:"description"`
	Image       string        `yaml:"image"`
	CPUs        uint8         `yaml:"cpus"`
	Memory      size          `yaml:"memory"`
	Disk        size          `yaml:"disk"`
	IdleTimeout time.Duration `yaml:"idle_timeout"` // stop the VM when unused
	MaxDuration time.Duration `yaml:"max_duration"` // stop the VM in any case
	DeleteAfter time.Duration `yaml:"delete_after"` // delete a stopped VM
	Network     Network       `yaml:"network"`

	// Secrets by name of the environment variable. In the file, an empty entry
	// stands for the default with that name, and file or allow replace only that
	// part of it. After loadConfig every entry is complete.
	Secrets map[string]*Secret `yaml:"secrets"`
}

// Network lists what a VM can reach. The zero value means no network at all.
type Network struct {
	Allow    []string `yaml:"allow"`    // HTTPS to these hosts
	Internet bool     `yaml:"internet"` // everything public, not the local network
}

// Secret is a credential that microsandbox inserts into HTTPS requests to the
// allowed hosts. The VM itself only gets a placeholder.
type Secret struct {
	File  string   `yaml:"file"`
	Allow []string `yaml:"allow"`

	value secretValue
}

// secretValue holds a secret behind a pointer. Printing it, or anything that
// contains it, shows an address, so it cannot end up in logs by accident.
type secretValue struct{ text *string }

// reveal returns the secret. It is empty if none was loaded.
func (s secretValue) reveal() string {
	if s.text == nil {
		return ""
	}
	return *s.text
}

// size is an amount of memory or disk space in MiB, written like 512m or 2g.
type size uint32

func (s *size) UnmarshalText(text []byte) error {
	number, unit := string(text), uint64(0)
	if n, ok := strings.CutSuffix(number, "m"); ok {
		number, unit = n, 1
	} else if n, ok := strings.CutSuffix(number, "g"); ok {
		number, unit = n, 1024
	}
	n, err := strconv.ParseUint(number, 10, 20)
	if err != nil || unit == 0 || n == 0 {
		return fmt.Errorf("invalid size %q, use for example 512m or 2g", text)
	}
	*s = size(n * unit)
	return nil
}

const (
	minTokenLength     = 32
	defaultDeleteAfter = 7 * 24 * time.Hour
)

var (
	environmentName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	secretName      = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	// A full domain name. IP addresses, wildcards and the words microsandbox
	// treats as groups ("private", "host") do not match.
	domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)
)

// loadConfig reads and checks the config file. Relative paths in it start at
// the directory of the config file.
func loadConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	c := &Config{Listen: "127.0.0.1:8080", Auth: "token", MaxRunning: 10, MaxSessions: 50}
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true) // a typo is an error, not a silently ignored setting
	if err := decoder.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: only one YAML document is allowed", path)
	}
	if err := c.check(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c *Config) check(dir string) error {
	if _, err := netip.ParseAddrPort(c.Listen); err != nil {
		return fmt.Errorf("listen: %q is not an address like 127.0.0.1:8080", c.Listen)
	}
	if c.MaxRunning < 1 || c.MaxSessions < c.MaxRunning {
		return errors.New("max_running must be at least 1 and max_sessions at least max_running")
	}
	if err := c.checkAuth(dir); err != nil {
		return err
	}
	// Sorted, so that the same mistake always gives the same message.
	for _, name := range slices.Sorted(maps.Keys(c.Secrets)) {
		if err := c.Secrets[name].load(name, dir); err != nil {
			return fmt.Errorf("secrets.%s: %w", name, err)
		}
	}
	if len(c.Environments) == 0 {
		return errors.New("environments: at least one is required")
	}
	for _, name := range slices.Sorted(maps.Keys(c.Environments)) {
		if err := c.checkEnvironment(name, dir); err != nil {
			return fmt.Errorf("environments.%s: %w", name, err)
		}
	}
	return nil
}

func (c *Config) checkAuth(dir string) (err error) {
	switch c.Auth {
	case "token":
		if c.TokenFile == "" {
			return errors.New(`token_file is required unless auth is "none"`)
		}
		if c.token, err = readSecret(dir, c.TokenFile); err != nil {
			return fmt.Errorf("token_file: %w", err)
		}
		if len(c.token.reveal()) < minTokenLength {
			return fmt.Errorf("token_file: the token needs at least %d characters", minTokenLength)
		}
	case "none":
		if c.TokenFile != "" {
			return errors.New(`token_file cannot be combined with auth "none"`)
		}
		if len(c.AllowedHosts) == 0 {
			return errors.New(`allowed_hosts is required when auth is "none"`)
		}
	default:
		return fmt.Errorf(`auth: %q is not "token" or "none"`, c.Auth)
	}
	for _, host := range c.AllowedHosts {
		if host == "" || host != strings.ToLower(host) || strings.ContainsAny(host, "/:* ") {
			return fmt.Errorf("allowed_hosts: %q must be a lowercase host name without port", host)
		}
	}
	return nil
}

// load checks a secret and reads its file.
func (s *Secret) load(name, dir string) (err error) {
	if !secretName.MatchString(name) {
		return errors.New("the name must look like an environment variable, for example API_TOKEN")
	}
	if s == nil || s.File == "" {
		return errors.New("file is required")
	}
	if len(s.Allow) == 0 {
		return errors.New("allow needs at least one host")
	}
	if err := checkDomains(s.Allow); err != nil {
		return fmt.Errorf("allow: %w", err)
	}
	s.value, err = readSecret(dir, s.File)
	return err
}

func (c *Config) checkEnvironment(name, dir string) error {
	e := c.Environments[name]
	if !environmentName.MatchString(name) {
		return errors.New("the name may only contain a-z, 0-9 and -, up to 32 characters")
	}
	if e == nil || e.Image == "" {
		return errors.New("image is required")
	}

	setDefault(&e.CPUs, 1)
	setDefault(&e.Memory, 1024)
	setDefault(&e.Disk, 4096)
	setDefault(&e.IdleTimeout, 30*time.Minute)
	setDefault(&e.MaxDuration, 8*time.Hour)
	setDefault(&e.DeleteAfter, defaultDeleteAfter)
	for _, d := range []time.Duration{e.IdleTimeout, e.MaxDuration, e.DeleteAfter} {
		if d < time.Second || d%time.Second != 0 {
			return fmt.Errorf("%s is not a positive number of whole seconds", d)
		}
	}

	if e.Network.Internet && len(e.Network.Allow) > 0 {
		return errors.New("network: use either allow or internet")
	}
	if err := checkDomains(e.Network.Allow); err != nil {
		return fmt.Errorf("network.allow: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(e.Secrets)) {
		secret := withDefault(e.Secrets[name], c.Secrets[name])
		if secret == nil {
			return fmt.Errorf("secrets.%s: there is no default with this name, set file and allow", name)
		}
		if err := secret.load(name, dir); err != nil {
			return fmt.Errorf("secrets.%s: %w", name, err)
		}
		for _, host := range secret.Allow {
			if !e.Network.Internet && !slices.Contains(e.Network.Allow, host) {
				return fmt.Errorf("secrets.%s: network does not allow %s", name, host)
			}
		}
		e.Secrets[name] = secret
	}
	return nil
}

// withDefault returns a copy of own in which missing fields come from def.
// Both can be nil. A list of hosts is replaced, never extended, so that nobody
// sends a secret to more hosts than the environment shows.
func withDefault(own, def *Secret) *Secret {
	if own == nil && def == nil {
		return nil
	}
	var s Secret
	if def != nil {
		s = *def
	}
	if own != nil {
		if own.File != "" {
			s.File = own.File
		}
		if own.Allow != nil {
			s.Allow = own.Allow
		}
	}
	return &s
}

func setDefault[T comparable](field *T, value T) {
	var zero T
	if *field == zero {
		*field = value
	}
}

func checkDomains(names []string) error {
	for _, name := range names {
		if len(name) > 253 || !domainName.MatchString(name) {
			return fmt.Errorf("%q is not a full lowercase domain name", name)
		}
	}
	return nil
}

// readSecret reads a one-line file. Errors never contain its content.
func readSecret(dir, path string) (secretValue, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return secretValue{}, err
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return secretValue{}, fmt.Errorf("%s is empty", path)
	}
	// Line breaks could smuggle additional headers into a request.
	if strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r > '~' }) {
		return secretValue{}, fmt.Errorf("%s must be a single line of printable ASCII", path)
	}
	return secretValue{&value}, nil
}
