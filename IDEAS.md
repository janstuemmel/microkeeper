# Ideas for later

Not part of the first version. Each entry says why it is useful, what it takes
and what it costs in safety. Nothing here is decided or tested unless it says so.

The first version consists of: config, sessions, MCP server with auth, files and
background jobs, cleanup of old sessions, container image.

## Index

**[Secrets](#secrets)**

* [Custom placeholders](#custom-placeholders): for programs that check the format of a token
* [Insert secrets only into chosen headers](#insert-secrets-only-into-chosen-headers): makes it harder for a VM to learn a secret
* [Secrets in the URL or body](#secrets-in-the-url-or-body): for services that do not use a header
* [Reload secrets without a restart](#reload-secrets-without-a-restart): new tokens reach existing sessions

**[Network](#network)**

* [Access to the local network](#access-to-the-local-network): reach single services at home
* [Wildcards and other ports](#wildcards-and-other-ports): allow `*.example.com` or ports other than 443
* [Ports to the outside](#ports-to-the-outside): show a web app running in a VM

**[Git](#git)**

* [Git over HTTPS](#git-over-https): use a token as secret, may already work
* [Git over SSH](#git-over-ssh): use an SSH key that the VM cannot read

**[Sessions](#sessions)**

* [Snapshots](#snapshots): start sessions from a prepared VM
* [Pause instead of stop](#pause-instead-of-stop): keep processes alive while idle
* [Shared files](#shared-files): a read-only volume for several sessions
* [Several tokens](#several-tokens): own limits and environments per user or client

**[Operation](#operation)**

* [REST API](#rest-api): for programs that do not speak MCP
* [Overview for the admin](#overview-for-the-admin): see, stop and delete running VMs
* [Metrics and audit log](#metrics-and-audit-log): which session ran which command
* [Unused images](#unused-images): delete them automatically

## Secrets

### Custom placeholders

A VM sees `$MSB_GITHUB_TOKEN` instead of the token. Programs that check the
format of a token before sending it may reject that. First test whether `gh`
really needs this.

    secrets:
      GITHUB_TOKEN:
        file: secrets/github_token
        allow: [api.github.com]
        placeholder: ghp_microkeeperplaceholder0000000000

* microsandbox supports it: `Placeholder` in `SecretEnvOptions`, up to 1024 bytes.
* The placeholder must be unique among the secrets of an environment and must not
  be a word that appears in normal requests, because it is replaced as text.

### Insert secrets only into chosen headers

By default the placeholder is replaced in every request header. If an allowed
host sends one of them back, the VM learns the secret. Limiting this to the
headers a service needs, usually `Authorization`, makes that harder.

* microsandbox supports it: `HeaderFields` in `SecretSubstitution`.
* Small change with a real benefit, so do this early. `Authorization` could be
  the default.

### Secrets in the URL or body

Some services expect the key as a query parameter or in the request body.
microsandbox supports both, with limits for bodies. Off unless configured,
because such values are more likely to be logged or sent back by the service.

### Reload secrets without a restart

Secret files are read once at the start. Stopped VMs keep the old value, so a
new token has to reach existing sessions too.

## Network

### Access to the local network

For services at home such as a Git server or a database.

    network:
      allow: [registry.npmjs.org]
      local: [192.168.188.20:5432]

* Today it is always blocked by the `multi-tenant` profile, even if a rule would
  allow it. Environments with `local` need the `single-tenant` profile, which
  also has looser limits. Those have to be set by hand then.
* Only single addresses with a port, never whole networks. The router, the host
  itself and cloud metadata addresses should stay blocked.
* An agent that reads something malicious could attack these services.

### Wildcards and other ports

`*.example.com`, or ports other than 443. Wildcards on domains where anybody can
get a subdomain are as open as the whole internet.

### Ports to the outside

Show a web app running in a VM to the user. microsandbox can publish ports, but
not in the `multi-tenant` profile. microkeeper could instead forward HTTP itself
under an unguessable address. Needs its own access control.

## Git

### Git over HTTPS

Probably works today with a token as secret for `github.com`, because
microsandbox also replaces placeholders in basic authentication. Test this first,
it may make SSH unnecessary.

### Git over SSH

Secrets are only inserted into HTTP requests, so a key would have to be in the VM.
podbox solves this with an SSH agent in the server: the VM can use the key but not
read it. microsandbox can connect a socket of the host to a VM (vsock), which
could carry the agent.

## Sessions

### Snapshots

Start new sessions from a prepared VM, for example with
dependencies installed. Never create one from a session that contained private
files.

### Pause instead of stop

Processes survive, but the memory stays in use.
Needs our own timer, microsandbox can only stop idle VMs.

### Shared files

A volume that several sessions can read. Sessions are no
longer fully separated then, so read-only at most.

### Several tokens

One per user or client, each with its own limits and
environments.

## Operation

### REST API

For programs that do not speak MCP.

### Overview for the admin

Running VMs, age, disk usage, stop and delete.
Must not be reachable for chats and must not show session keys.

### Metrics and audit log

Which session ran which command. Commands can contain
private data, so off by default.

### Unused images

Delete them automatically, microsandbox has a function for it.
