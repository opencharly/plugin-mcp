# client — the declarative `mcp:` check verb

## Overview

The `mcp:` check verb connects to Model Context Protocol servers declared by running
containers via `mcp_provide`, using
[github.com/modelcontextprotocol/go-sdk](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk)
(v1.5.0). The methods cover the full client surface: `ping`, `servers`, `list-tools`,
`list-resources`, `list-prompts`, `call`, `read`.

No MCP URL is ever typed by the user. The out-of-process plugin reads the target image's
`ai.opencharly.mcp_provide` OCI label through the generic `cc.ResolveImageLabel`
reverse-leg (`effectiveMCPProvides` in `resolve.go`). When the label leg fails — a
VM/host venue has no podman-inspectable image label (plugin-check declines with
`container for <name> is not running`) — the plugin falls back to the `mcp_provide`
declarations threaded through the check env (`spec.CheckEnv.MCPProvide`; a VM's declared
forward is threaded host-routable by plugin-check, so the dial reaches the VM's server
through the forwarded port). From either source it resolves `{{.ContainerName}}`
templates, applies pod-aware `localhost` rewriting, and maps the container-network URL to
a host-routable dial address via `cc.ResolveEndpoint`. An env-declared host-local
`127.0.0.1` URL is dialed as-is.

The verb is declarative only: it has no `charly check` subcommand (like `kube:` and
`spice:`). A `check:` step carrying `mcp:` dispatches through the provider registry like a
built-in verb — `ResolveVerb("mcp")` → grpcProvider → `Provider.Invoke` with the full `Op`
plus a `CheckEnv` snapshot. Exercise it with
`charly check live <image> --filter mcp`.

## Authoring shape

An `mcp:` step is a `check:` step: an ordered list item under a candy/box `plan:`. The
method name is the scalar value for a bare-method step (`mcp: ping`), or the `method:` key
of the `mcp:` map when the step carries mcp-exclusive fields (`tool:`, `uri:`, `input:`,
`mcp_name:`), which live inside the `mcp:` map. Only the shared matchers (`stdout:`,
`stderr:`, `exit_status:`) and `context:`/`timeout:`/`id:` stay siblings.

```yaml
- check: jupyter exposes its core notebook mcp tools
  context: [deploy]
  mcp: list-tools
  stdout:
    - contains: insert_cell
    - contains: execute_cell
```

`mcp:` steps are deploy-context only; the dialing methods need a running container with the
mcp port published (`servers` reads the image's metadata without dialing). `charly box validate` rejects a build-context mcp step at authoring time, and
`charly box check` skips it at runtime with
`mcp: <method> requires a running container (skip under charly check box)`.

## Methods

| Declarative step | Emits |
|---|---|
| `mcp: ping` | `ok` on a successful `ClientSession.Ping` |
| `mcp: servers` | `<name>\t<url>\t<transport>` per declared server (no dial; metadata only) |
| `mcp: list-tools` | `<name>\t<first-line-of-description>` per tool |
| `mcp: list-resources` | `<uri>\t<name>\t<mime>` per resource |
| `mcp: list-prompts` | `<name>\t<description>` per prompt |
| `mcp: {method: call, tool: …, input?: …}` | the returned `TextContent` payloads, one per line |
| `mcp: {method: read, uri: …}` | the returned resource text, one per line |

`call` parses `input:` as a JSON object (omit it for zero-arg tools); returned
`ImageContent`/`AudioContent` emit `[image content: <mime>, <N> bytes]` placeholders, and a
server-set `IsError: true` fails the step with the error text. `read` emits binary
resources as `[binary resource …]` placeholders. The provider pages through `NextCursor`,
so all results return in one invocation.

Every method accepts `mcp_name: <server>` inside the map (required when the image declares
more than one `mcp_provide`; without it the step fails with
`image provides multiple mcp servers; use mcp_name (available: …)`), a shared
`timeout:` sibling (default 30s), and the shared matchers.

```yaml
- check: the chrome-devtools mcp server responds
  context: [deploy]
  mcp:
    method: ping
    mcp_name: chrome-devtools
```

No image ships multiple providers today — the jupyter layers expose one server (`jupyter`)
and `chrome-devtools-mcp` exposes one (`chrome-devtools`); the modifier exists for future
compositions.

## Architecture

The host owns all podman / OCI-label / port-mapping machinery behind the class-generic
reverse-legs (`cc.ResolveImageLabel` for the declared servers, `cc.ResolveEndpoint` for the
host-routable address); the out-of-process provider resolves its endpoint through them and
builds one `*mcp.ClientSession` per invocation. The plugin inspects no container.

1. **Container resolution** (host): `resolveContainer(image, instance)` →
   `charly-<image>[-<instance>]`.
2. **Image ref + metadata** (host): `containerImageRef` → `ExtractMetadata` →
   `meta.MCPProvide`.
3. **Template substitution** (host): `{{.ContainerName}}` in the URL is replaced with the
   resolved container name.
4. **Pod-aware rewrite** (host): `podAwareMCPProvides` folds same-image entries so the URL
   host becomes `localhost`.
5. **Host-side port rewrite** (host): the URL host, when it is the container name or
   `localhost`, is looked up in `podman inspect`'s `NetworkSettings.Ports` (the same data
   that powers `${HOST_PORT:N}`) and rewritten to `127.0.0.1:<host-port>`; external URLs
   pass through. The pre-resolved provides and the single picked endpoint travel to the
   plugin in the `CheckEnv` snapshot.
6. **Transport pick** (plugin): `http` or empty → `StreamableClientTransport{Endpoint}`;
   `sse` → `SSEClientTransport{Endpoint}`; `streamable`/`streamable-http` are aliases of
   http; anything else errors at dial time with the declared transport echoed. The SDK's
   transports are struct literals — `Endpoint` is the only required field.
7. **Session** (plugin): `mcp.NewClient(…).Connect(ctx, transport, nil)` runs the
   `initialize` handshake and returns an open `ClientSession`; the provider evaluates the
   step's matchers and returns a `{status,message}` verdict. `defer session.Close()` always
   fires.

## The port-publishing gotcha

**Symptom:** a `mcp: ping` step fails with

```
mcp chrome-devtools: container port 9224/tcp is not published to a host port;
declare `ports: [9224:9224]` in the image or run the test from inside the pod
```

**Cause:** the image's OCI label declares the port, but the running container's quadlet
does not publish it because `charly.yml`'s per-image `port:` entry **replaces** the
image-declared list rather than appending to it. A new mcp-providing layer added to an
image whose `charly.yml` entry carries an explicit `port:` silently loses the new port.

**Fix:** add the mcp port to the instance's `charly.yml` entry, or remove the `port:`
override so the image default applies:

```yaml
sway-browser-vnc:
    pod:
        image: sway-browser-vnc
        port:
            - "5900:5900"
            - "9250:9222"
            - "9224:9224"   # the mcp port
```

Then `charly config <image>` and restart the service (`charly stop <image> && charly start
<image>`; `charly update` may no-op when the image tag has not changed). Instance-specific deployments (`-i <instance>`) declare their ports at
create time and are less prone to the drift.

**Verify:** `charly status <image> --json` lists the mcp port with a non-null host port,
and `charly check live <image> --filter mcp` passes.

## Validator coverage

`charly box validate` plus the CUE schema enforce the verb's shape; the required-modifier
checks run in `candy/plugin-mcp` at dispatch:

- the method name must be one of the seven; an unknown one lists the allowed set;
- `context` must include `deploy`, else `mcp: verb requires context:"deploy"`;
- `call` requires `tool:`, else `mcp: call requires modifier "tool"`;
- `read` requires `uri:`.

No other modifiers are required; `ping`, `servers` and the `list-*` methods take only the
optional `mcp_name:`.
