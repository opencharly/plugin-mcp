# server — `charly mcp serve`

## Overview

`charly mcp serve` runs the charly CLI as an MCP server. Every leaf command in the Kong
CLI tree (`box.build`, `status`, `check.run`, `config.setup`, `box.new.project`, …)
becomes a callable MCP tool. The catalog is generated from Kong struct tags by
reflection, host-side, over the hidden `charly __cli-model` seam — one tool per leaf
command, covering the build, test and deploy surface including the authoring verbs.

```bash
charly mcp serve                                # Streamable HTTP on 127.0.0.1:18765/mcp (loopback only)
charly mcp serve --listen 0.0.0.0:18765         # Opt in: bind all interfaces (normal inside a pod/VM)
charly mcp serve --listen 127.0.0.1:9999        # Custom port
charly mcp serve --path /api/mcp                # Custom HTTP path prefix (default /mcp)
charly mcp serve --stdio                        # Stdio transport for editor/LLM integration
charly mcp serve --read-only                    # Skip registering the destructive tools
```

The default bind is `127.0.0.1:18765` — loopback only, with the host system as the
security boundary. `--listen 0.0.0.0:18765` is the explicit opt-in for remote or container
reachability, which is normal inside a pod or VM where the container network is the
boundary. Server and client share one `github.com/modelcontextprotocol/go-sdk` in the same
plugin candy, so the wire format is identical and the `mcp:` check verb works against the
server unchanged.

The generated packages (`charly release-package`, the packaging section) ship
**non-autostarting systemd units, system and user scope** (rendered to
`/usr/lib/systemd/{system,user}/` by `sdk/packagekit`; deb/rpm/archlinux only). They are
installed and never enabled: the operator starts the server on demand
(`systemctl start charly-mcp` / `systemctl --user start charly-mcp`). Both units run
`charly mcp serve --listen 127.0.0.1:18765` with `WorkingDirectory=/etc/charly`. The
package ships that directory **empty** — no `charly.yml` — so the operator places the
project there; until then the server finds no local document and, for a project-dependent
tool call, falls back to a managed `--repo default` prefix and a network fetch of
`opencharly/charly`. `--no-default-repo` opts out: the server still runs, and those tools
error at call time. A user-scope server
additionally reads the invoking user's `~/.config/charly/charly.yml` on top of the system
config, through the layered merge (`/etc/charly` → user config → in-dir project, later
files winning).

## Architecture

The server is the `command:mcp` leg of `candy/plugin-mcp` (`serve.go`), fed by one hidden
host seam: `charly __cli-model` (`charly/cli_model_cmd.go`), which emits charly's assembled
Kong command tree — the core CLI struct plus the builtin command-provider grammar — as an
`sdk.CLIModel` JSON document on stdout. Core links no MCP SDK.

1. **Reflection (host-side).** At startup `buildMcpServer`
   fork/execs `charly __cli-model` (`fetchCLIModel`, deliberately with no project prefix —
   the model needs no project, so a cold-start network blip can never strip the prefix) and
   registers one tool per model leaf via `cliLeafToTool(leaf, destructive)`:
   - **Name**: the dot-joined command path (`box.build`, `check.run`, `config.setup`).
   - **Description**: the leaf's help, with `[destructive: …]` appended for mutating tools.
   - **InputSchema**: built from the model's args (`argToSchema`) — positionals required,
     flags optional, `enum:` surfaced. **A non-empty `default` in the CLI model IS the
     default** (D-DEF-1: no flag stands beside a default): it is emitted coerced to the
     property's type, and an absent or uncoercible one emits no `default`. **Every schema
     carries `additionalProperties: false`**, so the SDK rejects unknown keys before the
     handler runs.
   - **Annotations**: mutating tools get `DestructiveHint: &true`; everything else gets
     `ReadOnlyHint: true`.
2. **Destructive gating.** `mcpDestructivePaths` is the explicit allowlist of mutating tool
   paths (lifecycle, config, secrets, deploy, image build/scaffold/edit, layer edit, VM,
   udev, alias, record, tmux, settings). Under `--read-only`, `buildMcpServer` skips
   registering the mutating tools rather than gating them at runtime. `box.fetch` (an idempotent additive
   cache prime) and `box.cat` (a read-only file read) stay registered.
3. **Tool invocation — fork/exec.** `makeToolHandler` decodes the MCP
   JSON arguments, rebuilds a `[]string` argv via `argvFromJSON` (booleans → bare flag,
   slices → repeated `--flag=value`, positionals in model order), and `calls.run` runs
   `charly <prefix> <path> <args…>` as a subprocess; `assembleToolText` returns the
   subprocess's captured stdout as one `TextContent` (stderr travels with a failure). A failure becomes an `IsError: true` tool result, not
   an MCP-protocol error, so the caller sees the failure text.
4. **Project prefix.** Every tool call carries the managed prefix from
   `computeProjectPrefix`, computed so the environment stays authoritative:
   `CHARLY_PROJECT_DIR`/`CHARLY_PROJECT_REPO` set, or a `charly.yml` in the cwd, both
   suppress the prefix (the child resolves the project itself); `--no-default-repo` with no
   local project leaves it empty too; only otherwise is `--repo default` prepended. Children
   inherit the full environment — `childCharlyEnv` returns `os.Environ()` verbatim, with no
   `CHARLY_*` stripping.
5. **Transport.** `mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return
   server }, nil)` wraps the server for HTTP mode; `--stdio` runs the same server over the
   stdio transport.
6. **Stopping.** The server stops when its stdio client disconnects, or on Ctrl-C or SIGTERM
   in either mode. Every running tool call stops with it: `calls.stop` sends SIGTERM to the
   command's process group, kills what is left after 10 seconds, and only then does the server
   exit. Over HTTP a dropped connection stops nothing: the client may return to its session, so
   the call runs to its end.

## Deployment: the `charly-mcp` layer

```yaml
# candy/charly-mcp/charly.yml (summary; the candy's required version: is elided)
charly-mcp:
    candy:
        description: Runs the charly CLI itself as an MCP server (charly mcp serve) over Streamable HTTP on :18765
charly-mcp-candy:
    candy:
        - charly
        - '@github.com/opencharly/layer-supervisord'
charly-mcp-port:
    port:
        - 18765
charly-mcp-mcp_provide:
    mcp_provide:
        - name: charly
          url: "http://{{.ContainerName}}:18765/mcp"
          transport: http
charly-mcp-volumes:
    volumes:
        - name: project
          path: /workspace
charly-mcp-env:
    env:
        CHARLY_PROJECT_DIR: "/workspace"
charly-mcp-service:
    service:
        - name: charly-mcp
          exec: /usr/local/bin/charly mcp serve --listen :18765   # empty host = all interfaces
          restart: always
          enable: true
          scope: system
```

`charly-mcp` composes with `candy:` (meta-layer composition) rather than `require:`
because it adds no install of its own — it is pure wiring. Boxes that want the server add
`charly-mcp` to their candy list; boxes that want only the binary keep the `charly` candy
alone. Both keys reference other candies, but only `candy:` lets the using candy ship no
install files.

### Project-dir wiring

Build-mode tools (`box.build`, `box.inspect`, `box.list.*`) resolve `charly.yml` through
the process directory. The layer sets `CHARLY_PROJECT_DIR=/workspace` and mounts the
`project` volume there; `-C`/`--dir`/`CHARLY_PROJECT_DIR` is honoured before Kong dispatch,
which chdirs once. Three deployment patterns:

1. **Bind mount** — the canonical pattern: `charly config <image> --bind
   project=/path/to/opencharly` attaches a host checkout. The volume NAME `project` is the
   stable bind API; the container path `/workspace` is the generic workspace name.
2. **Remote pin** — set `CHARLY_PROJECT_REPO=opencharly/charly@<sha-or-ref>` in the
   container env (`charly config <image> -e CHARLY_PROJECT_REPO=…`). The CLI clones or hits
   its `~/.cache/charly/repos/` cache and chdirs there before dispatch.
3. **Auto-default** — with no `charly.yml` reachable, the server prepends a managed
   `--repo default` prefix to project-dependent tool calls; the child resolves and fetches
   the default-repo cache. The prefix applies only when nothing else expresses a project:
   an env-set `CHARLY_PROJECT_DIR`/`CHARLY_PROJECT_REPO` wins by precedence and suppresses
   it, and so does a `charly.yml` in the cwd. Because the layer permanently sets
   `CHARLY_PROJECT_DIR=/workspace`, a deployer who forgets the `--bind` still gets a running
   server (the tool-model fetch needs no project), but project-dependent tools report no
   project until `/workspace` holds a `charly.yml`. `--no-default-repo` opts out: the server
   still runs and project-dependent tools error at call time.

## Authoring tools

Every verb under `charly box …` and `charly candy …` becomes an MCP tool by reflection. The
authoring surface:

| MCP tool | What it does |
|---|---|
| `box.new.project` | Scaffold `charly.yml` (the build vocabulary is embedded in the binary), `candy/`, `.gitignore`. |
| `box.new.box` | Append a new image entry to `charly.yml`. |
| `box.new.candy` | Scaffold `candy/<name>/charly.yml` with a stub. |
| `box.set` | Set any value in `charly.yml` by dot-path; the value is parsed as YAML. |
| `box.add-candy` / `box.rm-candy` | Append / remove a layer from an image's `candy:` list (idempotent). |
| `candy.set` | Set any value in `candy/<name>/charly.yml` by dot-path. |
| `candy.add-rpm` / `add-deb` / `add-pac` / `add-aur` / `add-apk` | Append packages to a layer's `<format>.packages` list (idempotent; upgrades a scaffold's null `package:` to a sequence). |
| `box.fetch` / `box.refresh` | Pre-prime / re-clone the remote-repo cache (default `opencharly/charly`). |
| `box.write` / `box.cat` | Write / read any file under the project root; a path escaping the root is rejected. |

All YAML edits go through the `yaml.v3` node API, so comments and key order survive. The
generic helpers (`kit.SetByDotPath`, `kit.MappingChild`) live in `sdk/kit/yaml.go`; the box
editors in `candy/plugin-authoring/authoring_edit.go`; the candy command is the
compiled-in `command:candy` plugin.

```jsonc
// All called as MCP tool calls:
box.new.project   {"dir": "/tmp/hello"}
box.new.box     {"name": "hello", "base": "quay.io/fedora/fedora:43"}
box.new.candy     {"name": "hello-svc"}
candy.add-rpm       {"name": "hello-svc", "packages": ["openssh-server"]}
box.add-candy     {"image": "hello", "layer": "hello-svc"}
box.validate      {}
box.build         {"image": "hello"}
box.inspect       {"image": "hello"}
```

## Port choice and policy

`18765` is chosen for non-collision with the other MCP layers: `8888` jupyter-mcp, `9224`
chrome-devtools-mcp, `18789` openclaw gateway.

The server registers destructive tools with `DestructiveHint: true` rather than withholding
them; the LLM runtime is responsible for acting on the hint. For hostile-LLM or untrusted
network deployments, run with `--read-only` (which drops the mutating tools at
registration) and restrict reach with the tunnel or Traefik candy.
