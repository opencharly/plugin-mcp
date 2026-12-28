# plugin-mcp

The word `mcp`, for the Model Context Protocol in both directions. The check verb observes an MCP server, and core
compares what it saw with what the check expects. The command `charly mcp serve` is an MCP server whose tools are
charly's own commands.

## What it provides

- `verb:mcp` — takes one of three operations:

| Operation | What the check sees |
|---|---|
| `ping` | exit status 0 and the name and version of the server in `stdout`, or 1 when no MCP server answers |
| `tool` | the names of the server's tools in `stdout`, one per line; with `name`, that tool alone, or exit status 1 when the server does not have it |
| `call` | in `stdout`, the text that the tool named by `tool` answered, also when it calls its answer an error; then the exit status is 1 |

Each takes `endpoint`, the name of the endpoint that the stack provides with `protocol: mcp`. `call` takes the input
of the tool as `config`. A check that names no `exit_status` expects 0.

- `subcommand:mcp` — the command `charly mcp serve`:

| Option | Default | What it does |
|---|---|---|
| `--listen` | `127.0.0.1:18765` | the address of the HTTP server; this machine alone reaches the default |
| `--path` | `/mcp` | the path of its URL |
| `--stdio` | off | speaks MCP on stdin and stdout instead, for a client that starts the server itself |

## Check a server

The candy that brings the server says where it answers, under a name that you choose:

```yaml
provide:
    endpoint: {toolkit: {port: 8811, protocol: mcp, path: /mcp}}
```

A check of that candy, or of a deployment that has it, uses the name:

```yaml
- check: the tool server answers
  mcp: {ping: {endpoint: toolkit}}
  retry: {until: 30s}

- check: the server can read files
  mcp: {tool: {endpoint: toolkit, name: read_file}}

- check: the filesystem tool answers a call
  mcp: {call: {endpoint: toolkit, tool: read_file, config: {path: /etc/hostname}}}
  stdout: {contains: web}
```

- `call` really runs the tool, so name one that only reads: a check changes nothing.
- A server that does not answer is a result too: `stderr` says why, and `retry` waits for it. It has 3 seconds to
  start the session, which is charly's time for one connection.
- A tool that is slower than the `timeout` of the check ends the check.
- The server is reached over Streamable HTTP, at the port and path of its endpoint.

## Offer charly to an agent

```console
$ charly mcp serve
charly's commands are tools at http://127.0.0.1:18765/mcp
```

An agent that starts its servers itself takes the command `charly mcp serve --stdio`, or
`charly -C /srv/shop mcp serve --stdio` for the project in `/srv/shop`.

- Each command of charly is a tool, except `mcp` itself. A server that is started in a project also has the commands
  of that project's plugins. It reads them once, so restart it after you add a plugin.
- The name of a tool is the command as you type it, with an underscore for each space: `charly shop sync`, a command
  of your project's own plugin, is the tool `shop_sync`. Its input has the arguments by name.
- Each tool also takes `in_directory`, the directory its command runs in. For a second project in `/srv/other`, give
  `/srv/other`. A relative path starts at the directory of the server, and without `in_directory` the command runs
  there. If a command has an argument named `in_directory` itself, the input is that argument, and the command always
  runs in the directory of the server.
- A server has no tool for a command that only a plugin of that second project has. Start a second server for it, with
  `charly -C /srv/other mcp serve --stdio`.
- For a project on another machine, the agent takes the command `charly --host you@machine -C /srv/shop mcp serve
  --stdio`. The server then runs on that machine, in its `/srv/shop`, or without `-C` in your home directory there.
- A plugin that reads its words itself, such as `box`, has one tool. Its input is the list `args`: `[new, project, shop]`
  is `charly box new project shop`.
- A tool answers with everything the command wrote. `charly --format json mcp serve` asks each command for JSON.
- A command that a tool started is stopped when the agent cancels its request, when the client on stdio leaves and
  when the server ends.
- **Whoever reaches the server can run every command, and it asks for no password.** A tool that changes a deployment
  is marked destructive, which is a hint for the agent and no protection. At the default address, every user and
  program of this machine reaches it; a web page in a browser does not. Listen on another address only inside a
  container or a virtual machine that you can throw away.

Full reference: https://opencharly.ai/reference/plugin/github-com-opencharly-plugin-mcp/plugin-mcp/

## OpenCharly

**The hive coding tool for you and your agents.**

- Documentation: https://opencharly.ai
- Development happens in the [opencharly/opencharly](https://github.com/opencharly/opencharly) umbrella: its README is the development setup, its `AGENTS.md` is the rulebook.
- Issues: file them in this repository, through the org issue form.
