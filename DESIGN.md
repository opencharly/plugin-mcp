# DESIGN.md — plugin-mcp: the word `mcp`

The umbrella `DESIGN.md` holds the laws and the rules general to every word. This file holds the design of
the word `mcp`, which this repository serves. Its rules have ids of their own, `D-MCP-<n>`.

**D-MCP-1 The word `mcp` covers the Model Context Protocol in both directions:** its check verb observes an
MCP server through the endpoint its stack provides, and the command `charly mcp serve` is an MCP server
whose tools are charly's own commands.

**D-MCP-2 The `mcp` check verb takes one operation:** `ping`, which sees exit status 0 and the server's name
and version in `stdout`, or 1 when no MCP server answers; `tool`, which sees the names of the server's tools
in `stdout`, one per line, and with `name` that tool alone or exit status 1 when the server does not have it;
or `call`, which sees in `stdout` the text that the tool named by `tool` answered, also when it calls its
answer an error, and then exit status 1. Each takes `endpoint`, the name of the endpoint that the stack
provides with `protocol: mcp`; `call` takes the input of the tool as `config`. A check that names no
`exit_status` expects 0. The server is reached over Streamable HTTP, at the port and path of its endpoint, and
the check's venue must let core forward that port to the plugin.

**D-MCP-3 A server that does not answer is a result too:** `stderr` says why, and `retry` waits for it. The
server has 3 seconds to start the session, charly's time for one connection; a tool slower than the check's
`timeout` ends the check. `call` really runs the tool, so a check names one that only reads.

**D-MCP-4 `charly mcp serve` is an MCP server on HTTP at `--listen` (`127.0.0.1:18765` unless written) and
`--path` (`/mcp` unless written), or on stdin and stdout with `--stdio`.** One server serves the project in
whose folder it was started, for a step cannot name another folder. Each command of charly is a tool, except
`mcp` itself; a server started in a project also has the commands of that project's plugins, read once. The
commands come from `#Words`, each with its comment and schema; a tool starts its command with `run: word`,
checked and under the same hold. It makes JSON Schema out of the CUE: a tool's input has the arguments by
name from the command's definition, with the doc comment and default of each argument. A tool's name is the
command as typed with an underscore for each space (`shop_sync`), and `in_directory` gives the directory its
command runs in: the server's directory unless written, a relative path starting there, and a command whose
own argument is named `in_directory` takes that argument as its input and always runs in the server's
directory. A plugin that reads its words itself, such as `box`, has one tool whose input is the list `args`.

**D-MCP-5 A tool answers with everything the command wrote; `charly --json mcp serve` asks each command for JSON
(D-CMD-6).** A
tool that changes a deployment is marked destructive, which is a hint and no protection: whoever reaches the
server can run every command, and it asks for nobody's permission. A command that a tool started is stopped
when the agent cancels its request, when the client on stdio leaves and when the server ends.

## Shapes

`schema/mcp.cue` holds `#McpCheck` with its three alternates, `#McpAccess` and `#McpSubcommand`.
