# Ideas for later

Not part of the first version. Each entry says why it is useful, what it takes
and what it costs in safety. Nothing here is decided or tested unless it says so.

The first version consists of: config, sessions, MCP server with auth, files and
background jobs, cleanup of old sessions, container image.

## Index

Suggested order: [chosen headers](#insert-secrets-only-into-chosen-headers), then
[scripts](#scripts) and [variables](#environment-variables), then
[config reload](#reload-the-config-without-a-restart).

**[Environments](#environments)**

* [Scripts](#scripts): setup steps as commands instead of text in the description
* [Environment variables](#environment-variables): plain values such as `CI=true`
* [Other microsandbox settings](#other-microsandbox-settings): what we leave out and why

**[Secrets](#secrets)**

* [Custom placeholders](#custom-placeholders): for programs that check the format of a token
* [Insert secrets only into chosen headers](#insert-secrets-only-into-chosen-headers): makes it harder for a VM to learn a secret
* [Secrets in the URL or body](#secrets-in-the-url-or-body): for services that do not use a header
* [New secrets for existing sessions](#new-secrets-for-existing-sessions): replace a token without a new session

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

* [Reload the config without a restart](#reload-the-config-without-a-restart): change environments while VMs keep running
* [REST API](#rest-api): for programs that do not speak MCP
* [Check free memory and disk](#check-free-memory-and-disk): refuse new VMs before the host is full
* [Overview for the admin](#overview-for-the-admin): see, stop and delete running VMs
* [Metrics and audit log](#metrics-and-audit-log): which session ran which command
* [Unused images](#unused-images): delete them automatically

## Environments

### Scripts

Setup steps are text in `description` today, and the agent has to copy them.

    environments:
      workspace:
        scripts:
          setup-auth: |
            gh auth setup-git
            echo '//registry.npmjs.org/:_authToken=${NPM_TOKEN}' > ~/.npmrc

* microsandbox supports it: `WithScripts`. Tested with the `workspace` image: the
  scripts are in the `PATH`, run as the user of the image, and may start with `#!`.
* `session_create` should list the names, so that `description` need not.
* The agent runs them itself. They do not start automatically.

### Environment variables

    env:
      CI: "true"

* microsandbox supports it: `WithEnv`. Tested.
* A name that is also a secret of the environment must be an error.
* Not for credentials, the VM sees these values.

### Other microsandbox settings

A Sandboxfile can do more. We keep our own small format, because bind mounts,
open ports or an open network would weaken the separation of the sessions.

* `workdir`, `patches`, `tmpfs`: harmless, but no need yet. Images have a start
  directory, and a script can create small files.
* Named volumes, for example as a package cache: not writable, because sessions
  could manipulate each other. See [Shared files](#shared-files).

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
* Tested with `Authorization` only: bearer and basic authentication still work,
  any other header just gets the placeholder.
* `Authorization` should be the default. An optional field `headers` is needed for
  services that use another one, such as `x-api-key`.
* Small change with a real benefit, so do this first.

### Secrets in the URL or body

Some services expect the key as a query parameter or in the request body.
microsandbox supports both, with limits for bodies. Off unless configured,
because such values are more likely to be logged or sent back by the service.

### New secrets for existing sessions

A VM keeps the secrets it was created with, even after a restart of microkeeper
or a [config reload](#reload-the-config-without-a-restart). microsandbox can
change them later: `Modify` with `Secrets`. Not tested.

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

### Reload the config without a restart

Restarting the container stops all running VMs, even for a small change.

* Check the config and the secret files for changes regularly. If the new config
  is invalid, keep the old one and log the error.
* Reload environments, secrets and limits. `listen`, `auth`, the token and
  `allowed_hosts` still need a restart.
* Mount the directory of `config.yaml`, not the file. Many editors replace a file
  when saving, and the container would keep seeing the old one.
* Existing sessions keep their settings, see
  [New secrets for existing sessions](#new-secrets-for-existing-sessions).
* Clients may remember the list of environments until they reconnect. The error for
  an unknown environment should therefore list the valid names.
* A directory like `conf.d` with one file per environment is not needed for this,
  but could follow.

### REST API

For programs that do not speak MCP.

### Check free memory and disk

`cpus`, `memory` and `disk` are upper limits, nothing is reserved. All VMs together
can therefore ask for more than the host has. microkeeper could refuse to create or
start a VM when too little memory or disk is free.

* Measured with a limit of 4 GB: an idle VM uses about 240 MB, and memory it no
  longer needs goes back to the host within seconds.
* The disk file only grows. Space of deleted files is used again inside the VM, but
  the host gets it back only when the session is deleted.
* This does not help when VMs that already run need more later. Until then, choose
  `max_running` and `max_sessions` so that the limits fit the host.

### Overview for the admin

Running VMs, age, disk usage, stop and delete.
Must not be reachable for chats and must not show session keys.

### Metrics and audit log

Which session ran which command. Commands can contain
private data, so off by default.

### Unused images

Delete them automatically, microsandbox has a function for it.
