// Package mcp is both roles of the word `mcp`. The check verb observes an MCP server: whether it answers, the
// tools it has or what one of them answers. Core compares what it saw with what the check expects (D-ROLE-5).
// The command `charly mcp serve` is such a server, and its tools are charly's commands (D-PROTO-25).
//
// One server serves it in both places a plugin runs: core calls NewServer in its own process for
// the copy its binary carries, and cmd/serve starts the same server as a process of its own
// (D-CORE-4, D-PROTO-3).
package mcp

import (
	"context"
	"embed"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opencharly/plugin-mcp/params"
	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

//go:embed cue.mod schema
var schema embed.FS

type server struct {
	*sdk.Meta
	*sdk.CheckRow
}

// NewServer is the plugin's method-table server.
func NewServer() pb.CharlyServer {
	describe := spec.DescribeOutput{Module: "github.com/opencharly/plugin-mcp"}
	describe.Method.Verb = map[string][]spec.Word{"mcp": {"check"}}
	describe.Method.Subcommand = map[string][]spec.Word{"mcp": {"run"}}
	return server{sdk.NewMeta(describe), sdk.NewVerbRow(schema, "schema", "mcp", observe)}
}

// looks is what a check writes under `mcp`, #McpCheck: the schema lets through one of them, and no other.
type looks struct {
	Ping *params.McpCheckEndpoint `json:"ping"`
	Tool *params.McpCheckTool     `json:"tool"`
	Call *params.McpCheckCall     `json:"call"`
}

func observe(ctx context.Context, check *sdk.VerbCheck, in looks) (spec.CheckOutput, error) {
	var endpoint spec.Name
	var look func(context.Context, *mcp.ClientSession) (spec.CheckOutput, error)
	switch {
	case in.Ping != nil:
		endpoint, look = in.Ping.Endpoint, ping
	case in.Tool != nil:
		endpoint, look = in.Tool.Endpoint, in.tool
	default:
		endpoint, look = in.Call.Endpoint, in.call
	}
	at, err := reach(ctx, check, endpoint)
	if err != nil {
		return spec.CheckOutput{}, err
	}
	out, err := visit(ctx, at, check.DialTimeout(), look)
	if err != nil { // a server that does not answer is a result, so that `retry` waits for it
		return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error() + "\n"}, nil
	}
	return out, nil
}

// place is an endpoint for this process: its URL here, and the host and port that a program in the venue asks for.
type place struct{ url, host string }

func reach(ctx context.Context, check *sdk.VerbCheck, name spec.Name) (at place, err error) {
	endpoint, err := check.Endpoint(name)
	if err != nil {
		return at, err
	}
	if endpoint.Protocol != "mcp" || endpoint.Transport != "tcp" {
		return at, callerror.Errorf("invalid", "the endpoint %q is no `protocol: mcp` over tcp", name)
	}
	address, err := check.Forward(ctx, endpoint.Host, endpoint.Port)
	return place{
		url:  (&url.URL{Scheme: "http", Host: address, Path: string(endpoint.Path)}).String(),
		host: net.JoinHostPort(string(endpoint.Host), strconv.Itoa(int(endpoint.Port))),
	}, err
}

// asking sends each request for the host it has, whatever address it goes to: endpoints of one port may differ in
// their host alone (D-CAP-8).
type asking struct {
	http.RoundTripper
	host string
}

func (a asking) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = a.host
	return a.RoundTripper.RoundTrip(r)
}

// visit has one session with the server, which ends with the look. A server that has not started the session after
// wait does not answer.
func visit(ctx context.Context, at place, wait time.Duration, look func(context.Context, *mcp.ClientSession) (spec.CheckOutput, error)) (spec.CheckOutput, error) {
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	late := time.AfterFunc(wait, func() { end(fmt.Errorf("no MCP server answered in %s", wait)) })
	connections := &http.Transport{}
	defer connections.CloseIdleConnections()
	server, err := mcp.NewClient(&mcp.Implementation{Name: "charly", Version: "check"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             at.url,
		HTTPClient:           &http.Client{Transport: asking{connections, at.host}},
		MaxRetries:           -1, // `retry` of the check asks again
		DisableStandaloneSSE: true,
	}, nil)
	if !late.Stop() {
		return spec.CheckOutput{}, context.Cause(ctx)
	}
	if err != nil {
		return spec.CheckOutput{}, err
	}
	out, err := look(ctx, server)
	_ = server.Close() // what was seen stands, whatever the server makes of the farewell
	return out, err
}

// ping puts the name and the version of the server in stdout.
func ping(ctx context.Context, server *mcp.ClientSession) (spec.CheckOutput, error) {
	if err := server.Ping(ctx, nil); err != nil {
		return spec.CheckOutput{}, err
	}
	about := server.InitializeResult().ServerInfo
	return spec.CheckOutput{Stdout: strings.TrimSpace(about.Name+" "+about.Version) + "\n"}, nil
}

// tool puts the names of the server's tools in stdout, one per line, or the one that is asked for.
func (in looks) tool(ctx context.Context, server *mcp.ClientSession) (spec.CheckOutput, error) {
	asked := string(in.Tool.Name)
	var names strings.Builder
	for t, err := range server.Tools(ctx, nil) {
		if err != nil {
			return spec.CheckOutput{}, err
		}
		if asked == "" || t.Name == asked {
			names.WriteString(t.Name + "\n")
		}
	}
	if asked != "" && names.Len() == 0 {
		return spec.CheckOutput{}, fmt.Errorf("the server has no tool %s", asked)
	}
	return spec.CheckOutput{Stdout: names.String()}, nil
}

// call puts the text of the tool's answer in stdout and the answer itself in observed. An answer the tool itself
// calls an error has exit status 1.
func (in looks) call(ctx context.Context, server *mcp.ClientSession) (spec.CheckOutput, error) {
	input := in.Call.Config
	if input == nil {
		input = spec.Opaque{}
	}
	answer, err := server.CallTool(ctx, &mcp.CallToolParams{Name: string(in.Call.Tool), Arguments: input})
	if err != nil {
		return spec.CheckOutput{}, err
	}
	var said strings.Builder
	for _, part := range answer.Content {
		if text, is := part.(*mcp.TextContent); is {
			said.WriteString(strings.TrimSuffix(text.Text, "\n") + "\n")
		}
	}
	out := spec.CheckOutput{Stdout: said.String(), Observed: spec.Opaque{
		"content": answer.Content, "structuredContent": answer.StructuredContent, "isError": answer.IsError,
	}}
	if answer.IsError {
		out.ExitStatus = 1
	}
	return out, nil
}
