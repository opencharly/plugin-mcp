package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opencharly/plugin-mcp/params"
	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// commands is every command of the word `mcp`, by its path.
type commands struct {
	Serve *params.McpServeArgument `json:"serve"`
}

func (server) Run(stream pb.Charly_RunServer) error {
	return sdk.ServeCommandTable(stream, "mcp", func(ctx context.Context, c sdk.Command, typed commands) error {
		return serve(ctx, c, *typed.Serve)
	})
}

// serve offers the commands of the call until it ends or, on stdio, the client leaves.
func serve(ctx context.Context, c sdk.Command, asked params.McpServeArgument) error {
	core, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return err
	}
	offered, err := offer(ctx, core, c)
	if err != nil {
		return err
	}
	if asked.Stdio {
		return offered.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(c.Stdin), Writer: unclosed{c.Stdout}})
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", string(asked.Listen))
	if err != nil {
		return err
	}
	tools := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return offered }, nil)
	// A page of another origin that a browser on this machine has open is refused. The handler of the tools refuses the
	// host that such a page can give the loopback address by itself.
	own := http.NewCrossOriginProtection()
	web := &http.Server{Handler: own.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != string(asked.Path) { // not a pattern of ServeMux, which panics on some paths
			http.NotFound(w, r)
			return
		}
		tools.ServeHTTP(w, r)
	})), BaseContext: func(net.Listener) context.Context { return ctx }}
	defer context.AfterFunc(ctx, func() { _ = web.Close() })()
	at := url.URL{Scheme: "http", Host: listener.Addr().String(), Path: string(asked.Path)}
	_, _ = fmt.Fprintf(c.Stderr, "charly's commands are tools at %s\n", &at) // it fails only with the call, which ends the server
	return web.Serve(listener)
}

// offer is a server with a tool for each command of the call but those of this word.
func offer(ctx context.Context, core *sdk.Executor, c sdk.Command) (*mcp.Server, error) {
	stored, err := core.Get(ctx, spec.StoreKeyWire{Command: &struct{}{}})
	if err != nil {
		return nil, err
	}
	offered := mcp.NewServer(&mcp.Implementation{Name: "charly"}, nil)
	for _, command := range *stored.Command {
		if command.Word == "mcp" && command.Namespace == "" {
			continue
		}
		says := command.Description
		if command.Summary != says { // a word that is one command has one text (D-PROTO-25)
			says = command.Summary + "\n\n" + says
		}
		handler := start(ctx, core, c, command) // before input, which adds to the arguments of the command
		tool := &mcp.Tool{Name: toolName(command), Description: string(says), InputSchema: input(command.Argument)}
		if command.Mutates { // of any other command core only says that it changes no deployment
			tool.Annotations = &mcp.ToolAnnotations{DestructiveHint: &command.Mutates}
		}
		offered.AddTool(tool, handler)
	}
	return offered, nil
}

// inDirectory is the input of a tool that says where its command runs.
const inDirectory = "in_directory"

// hasOwnDirectory reports whether the command has an argument by the name inDirectory. Then the input is that
// argument, and the command always runs in the directory of the server.
func hasOwnDirectory(command spec.CommandReport) bool {
	own, _ := command.Argument["properties"].(map[string]any)
	_, has := own[inDirectory]
	return has
}

// input is the schema of a tool's input: that of the arguments of its command, with inDirectory added.
func input(argument spec.Opaque) spec.Opaque {
	properties := map[string]any{inDirectory: map[string]any{
		"type": "string",
		"description": "The directory the command runs in: an absolute path, or one relative to the directory " +
			"the server was started in, which is the default.",
	}}
	if own, ok := argument["properties"].(map[string]any); ok {
		maps.Copy(properties, own)
	}
	argument["properties"] = properties
	return argument
}

// toolName is the command as it is typed, with an underscore for each space: `shop_sync`. What is typed has no
// underscore, so no two commands have one name.
func toolName(command spec.CommandReport) string {
	typed := strings.ReplaceAll(key(command), "_", "-")
	return strings.ReplaceAll(strings.TrimSpace(typed+" "+string(command.Path)), " ", "_")
}

// key is the word of the command as a key has it (D-PROTO-25).
func key(command spec.CommandReport) string {
	if command.Namespace == "" {
		return string(command.Word)
	}
	return string(command.Namespace) + "." + string(command.Word)
}

// start is the handler of a command's tool: it starts the command and answers with what it wrote. The command
// ends with the request and with the server.
func start(served context.Context, core *sdk.Executor, c sdk.Command, command spec.CommandReport) mcp.ToolHandler {
	own := hasOwnDirectory(command)
	return func(asked context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var config spec.Opaque
		if len(request.Params.Arguments) > 0 {
			if err := json.Unmarshal(request.Params.Arguments, &config); err != nil {
				return nil, err
			}
		}
		if config == nil { // a client may leave the arguments out, or send null
			config = spec.Opaque{}
		}
		directory := string(c.Directory)
		if named, ok := config[inDirectory]; ok && !own {
			at, ok := named.(string)
			if !ok {
				return nil, fmt.Errorf("%s: %v is no path", inDirectory, named)
			}
			if !filepath.IsAbs(at) {
				at = filepath.Join(directory, at)
			}
			directory = at
			delete(config, inDirectory)
		}
		if command.Path != "" {
			config = spec.Opaque{string(command.Path): config}
		}
		ctx, end := context.WithCancel(served) // it has the header of the call, which a request has not
		defer end()
		defer context.AfterFunc(asked, end)()
		var out bytes.Buffer // stdout and stderr, in the order they came
		err := core.RunCommand(ctx, "subcommand:"+key(command),
			spec.RunInput{Config: config, Directory: spec.Directory(directory), Format: c.Format}, sdk.CommandIO{Stdout: &out, Stderr: &out})
		if err != nil {
			_, _ = fmt.Fprintf(&out, "%s\n", err)
		}
		return &mcp.CallToolResult{IsError: err != nil, Content: []mcp.Content{&mcp.TextContent{Text: out.String()}}}, nil
	}
}

// unclosed is the output of the command, which is not the server's to close.
type unclosed struct{ io.Writer }

func (unclosed) Close() error { return nil }
