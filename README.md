# microkeeper

MCP server that gives every AI chat its own Linux microVM.

You define environments, the chat picks one and runs commands in it. Built on
[microsandbox](https://github.com/superradcompany/microsandbox), so each session
has its own kernel instead of sharing yours.

* **Separate:** a session can only be reached with its random key.
* **Limited network:** none, chosen hosts or the public internet. Never your local network.
* **Secrets stay outside:** the VM only sees a placeholder. The real value is
  inserted into HTTPS requests to the hosts you allow.

Work in progress, see [IDEAS.md](IDEAS.md) for what may come.

## Quick start

You need Linux with KVM and Podman. Your user must be in the `kvm` group, and the
group must be active in your terminal (`id -nG`), otherwise no VM starts.

```sh
git clone https://github.com/janstuemmel/microkeeper.git
cd microkeeper/example
openssl rand -hex 32 > secrets/token
echo none | tee secrets/github_token secrets/npm_token # or your real tokens
podman compose up -d
```

The server is now at `http://localhost:8080/mcp`.

## Configuration

A minimal `config.yaml`:

```yaml
listen: 0.0.0.0:8080 # inside the container
token_file: secrets/token

environments:
  workspace:
    description: Ubuntu with git, gh, Node.js, Go and Python. User agent with sudo
    image: docker.io/docker/sandbox-templates:shell
    cpus: 4
    memory: 4g
    disk: 20g
    network:
      internet: true # or allow: [github.com], without network there is none
    secrets:
      GITHUB_TOKEN: # empty: use the default
      NPM_TOKEN:
        file: secrets/npm_work # own value, allow comes from the default

secrets: # defaults
  GITHUB_TOKEN: # used by gh, and by git after: gh auth setup-git
    file: secrets/github_token
    allow: [github.com, api.github.com]
  NPM_TOKEN:
    file: secrets/npm_token
    allow: [registry.npmjs.org]
```

An environment only gets the secrets it lists. It can use a default, replace its
`file` or `allow`, or define a secret of its own with both. Every secret file must
exist, otherwise the server does not start.

The matching `compose.yaml`:

```yaml
services:
  microkeeper:
    image: ghcr.io/janstuemmel/microkeeper:latest
    init: true
    ports:
      - 127.0.0.1:8080:8080
    devices:
      - /dev/kvm
    group_add:
      - keep-groups # passes on your kvm group
    volumes:
      - ./config.yaml:/etc/microkeeper/config.yaml:ro
      - ./secrets:/etc/microkeeper/secrets:ro
      - data:/data

volumes:
  data:
```

The files in [example/](example) also show timeouts and a hardened container.
Restart the server after changing the config. This stops running VMs, their files
are kept.

## Connect a client

Claude Code, for example:

```sh
claude mcp add --scope user --transport http microkeeper http://localhost:8080/mcp \
  --header "Authorization: Bearer $(cat secrets/token)"
```

Web clients need a public HTTPS address, so put a reverse proxy in front.

| Tool | Purpose |
|---|---|
| `session_create` | Start a VM and get its session key |
| `session_status` | Show if the VM runs and when it is stopped or deleted |
| `exec` | Run a shell command for up to 2 minutes, or longer in the background |
| `job_status`, `job_output`, `job_kill` | Follow, read or end background jobs |
| `read_file`, `write_file`, `edit_file` | Work on text files up to 1 MB, without shell quoting |
| `session_delete` | Delete the VM and its files |

An unused VM is stopped and starts again with the next command. Background jobs keep
it running, but not longer than `max_duration`. When a VM was stopped for
`delete_after` (7 days by default), it is deleted with all files.

Tools return short results to save context. Long output of `exec` is saved to a file
in the VM, where the chat can search it.

## Look into a session

The container includes `msb`, the microsandbox client. Run it from the directory
with your `compose.yaml`:

```sh
podman compose exec microkeeper msb ls                           # list VMs
podman compose exec microkeeper msb exec -t mk-... -- bash -l    # shell as the user of the image
podman compose exec microkeeper msb ssh mk-...                   # shell as root
```

VM names are hashes of the session key. To find the VM of a key:

```sh
printf %s "$SESSION_KEY" | sha256sum # the name is mk- and this hash
```

## Security

* Whoever has the token can create sessions and run commands in them.
* Whoever can access the container can look into every session.
* Allow secrets only for hosts you trust: a host that sends the value back
  reveals it to the VM.
