# plugin-mcp — agent rules

> The org rulebook is the umbrella [`AGENTS.md`](https://github.com/opencharly/opencharly/blob/main/AGENTS.md)
> (opencharly/opencharly). It governs this repo. This file adds the rules only this repo has; read
> the org rulebook first. The D-numbers are rows of the umbrella's
> [`DESIGN.md`](https://github.com/opencharly/opencharly/blob/main/DESIGN.md), and the `mcp` word's of this repository's
> [`DESIGN.md`](DESIGN.md).

## C0 for this repo

- `/charly-internals:plugin` — before any change to the verb, the command or the manifest.
- `/charly-internals:go` — before any change to Go code or to `schema/mcp.cue`.
- `/charly-check:check` — before a check is written or run.

## The tools are what core reports

*Enforces: C4 (D-MCP-4).* **When:** a tool of `charly mcp serve` lacks something or says it wrong. **Do:** change the
definition of that command in its own plugin. This repository has no list of commands, and it never runs the charly
binary. **Done when:** `serve.go` names no command but `mcp`.

## No command outlives who asked for it

*Enforces: C8 (D-MCP-5).* **When:** you change how the server or a call ends. **Do:** end the command with the
request, with the client on stdio and with the server. **Done when:** `TestNoCommandOutlivesWhoAskedForIt` passes.

## The gate

Before a push, run the commands of every class the change has, in this repository's root:

| Change class | Command |
|---|---|
| `schema/mcp.cue` | `go test ./params -update` first: it generates `params/cue_types_gen.go` again |
| Go code or the schema | `go vet ./...`, `golangci-lint run ./...`, `go test -race ./...` |
| A `charly.yml` | `charly box validate` |

## Where things are documented

- `README.md` — what the verb and the command do and how to use them.
- `schema/mcp.cue` — the input the verb takes and the arguments of the command.
