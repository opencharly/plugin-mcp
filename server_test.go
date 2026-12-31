package mcp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opencharly/sdk/plugintest"
	"github.com/opencharly/spec/spec"
)

type object = map[string]any

// toolkit is an MCP server at /mcp with 60 tools `spare-<n>`, more than it lists on one page, `read_file`, `fail` and
// `echo`, which answers with its input as it came.
func toolkit(t *testing.T) (address string, ended *atomic.Int32) {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "toolkit", Version: "1.2"}, &mcp.ServerOptions{PageSize: 25})
	type file struct {
		Path string `json:"path"`
	}
	for i := range 60 {
		mcp.AddTool(server, &mcp.Tool{Name: "spare-" + strconv.Itoa(i)}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return nil, nil, nil
		})
	}
	mcp.AddTool(server, &mcp.Tool{Name: "read_file"}, func(_ context.Context, _ *mcp.CallToolRequest, in file) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "content of " + in.Path}, &mcp.ImageContent{MIMEType: "image/png"}, &mcp.TextContent{Text: "end\n"}}}, nil, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "fail"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "no such thing"}}}, nil, nil
	})
	server.AddTool(&mcp.Tool{Name: "echo", InputSchema: object{"type": "object"}}, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(r.Params.Arguments)}}}, nil
	})
	return site(t, server)
}

// site serves an MCP server at /mcp. ended counts the sessions its clients have ended.
func site(t *testing.T, server *mcp.Server) (address string, ended *atomic.Int32) {
	t.Helper()
	ended = new(atomic.Int32)
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	routes := http.NewServeMux()
	routes.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			ended.Add(1)
		}
		stream.ServeHTTP(w, r)
	})
	site := httptest.NewServer(routes)
	t.Cleanup(site.Close)
	return strings.TrimPrefix(site.URL, "http://"), ended
}

// at gives a check the endpoint `toolkit` at this address.
func at(t *testing.T, address, protocol string) object {
	t.Helper()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return object{"dial_timeout": "3s", "endpoint": object{"toolkit": object{"host": host, "port": number, "transport": "tcp", "protocol": protocol, "path": "/mcp"}}}
}

func TestTheServerIsObserved(t *testing.T) {
	address, ended := toolkit(t)
	plugin := plugintest.Start(t, "./cmd/serve", plugintest.NewVenue(""))
	look := func(operation string, more object) spec.CheckOutput {
		t.Helper()
		input := object{"endpoint": "toolkit"}
		for k, v := range more {
			input[k] = v
		}
		seen, failed := plugintest.Check(t.Context(), t, plugin, "mcp", object{operation: input}, at(t, address, "mcp"))
		if failed != "" {
			t.Fatalf("%s %v: %s", operation, more, failed)
		}
		return seen
	}
	for name, c := range map[string]struct {
		operation string
		more      object
		status    int
		stdout    string
		stderr    string
	}{
		"ping":                 {"ping", nil, 0, "toolkit 1.2\n", ""},
		"a tool":               {"tool", object{"name": "read_file"}, 0, "read_file\n", ""},
		"no such tool":         {"tool", object{"name": "read"}, 1, "", "the server has no tool read\n"},
		"a call":               {"call", object{"tool": "read_file", "config": object{"path": "/etc/hostname"}}, 0, "content of /etc/hostname\nend\n", ""},
		"a call without input": {"call", object{"tool": "echo"}, 0, "{}\n", ""},
		"a tool that fails":    {"call", object{"tool": "fail"}, 1, "no such thing\n", ""},
		"a call of no tool":    {"call", object{"tool": "none"}, 1, "", "none"},
		"a call, wrong type":   {"call", object{"tool": "read_file", "config": object{"path": 1}}, 1, "path", ""},
	} {
		seen := look(c.operation, c.more)
		if seen.ExitStatus != c.status || (c.status == 0 && seen.Stdout != c.stdout) || !strings.Contains(seen.Stdout, c.stdout) || !strings.Contains(seen.Stderr, c.stderr) {
			t.Errorf("%s: observed %+v, want exit status %d, %q and %q", name, seen, c.status, c.stdout, c.stderr)
		}
	}
	if tools := strings.Fields(look("tool", nil).Stdout); len(tools) != 63 {
		t.Errorf("the check sees %d tools, want all 63: %v", len(tools), tools)
	}
	if answer := look("call", object{"tool": "fail"}).Observed; answer["isError"] != true {
		t.Errorf("observed %v, want the whole answer of the tool", answer)
	}
	if ended.Load() != 10 {
		t.Errorf("%d of 10 checks have ended their session", ended.Load())
	}
}

func TestAServerWithoutToolsHasNone(t *testing.T) {
	address, _ := site(t, mcp.NewServer(&mcp.Implementation{Name: "bare"}, nil))
	seen, failed := plugintest.Check(t.Context(), t, plugintest.Start(t, "./cmd/serve", plugintest.NewVenue("")), "mcp", object{"tool": object{"endpoint": "toolkit"}}, at(t, address, "mcp"))
	if failed != "" || seen.ExitStatus != 0 || seen.Stdout != "" {
		t.Errorf("observed %+v, error %q; want no tool and exit status 0", seen, failed)
	}
}

func TestAServerThatRefusesARequestIsAResult(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "broken"}, nil)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, r mcp.Request) (mcp.Result, error) {
			if method == "ping" || strings.HasPrefix(method, "tools/") {
				return nil, errors.New("not now")
			}
			return next(ctx, method, r)
		}
	})
	address, _ := site(t, server)
	plugin := plugintest.Start(t, "./cmd/serve", plugintest.NewVenue(""))
	for operation, input := range map[string]object{"ping": {"endpoint": "toolkit"}, "tool": {"endpoint": "toolkit"}, "call": {"endpoint": "toolkit", "tool": "any"}} {
		seen, failed := plugintest.Check(t.Context(), t, plugin, "mcp", object{operation: input}, at(t, address, "mcp"))
		if failed != "" || seen.ExitStatus != 1 || !strings.Contains(seen.Stderr, "not now") {
			t.Errorf("%s: observed %+v, error %q; want exit status 1 and the refusal", operation, seen, failed)
		}
	}
}

func TestAServerThatDoesNotAnswerIsAResult(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", plugintest.NewVenue(""))
	web := httptest.NewServer(http.NotFoundHandler())
	defer web.Close()
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for what, c := range map[string]struct{ address, says string }{
		"a web server without MCP":     {strings.TrimPrefix(web.URL, "http://"), "Not Found"},
		"a server that does not speak": {silent.Addr().String(), "no MCP server answered in 200ms"},
		"no server":                    {strings.TrimPrefix(closed.URL, "http://"), "connection refused"},
	} {
		with := at(t, c.address, "mcp")
		with["dial_timeout"] = "200ms"
		seen, failed := plugintest.Check(t.Context(), t, plugin, "mcp", object{"ping": object{"endpoint": "toolkit"}}, with)
		if failed != "" || seen.ExitStatus != 1 || !strings.Contains(seen.Stderr, c.says) {
			t.Errorf("%s: observed %+v, error %q; want exit status 1 and %q", what, seen, failed, c.says)
		}
	}
}

// TestTheServerSeesItsOwnHost: the server is reached at another address than a program in the venue uses, and two
// endpoints of one port may differ in their host (D-MCP-2).
func TestTheServerSeesItsOwnHost(t *testing.T) {
	hosts := make(chan string, 10)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hosts <- r.Host
		http.NotFound(w, r)
	}))
	defer web.Close()
	venue := plugintest.NewVenue("")
	venue.Listen("tools.internal:8811", strings.TrimPrefix(web.URL, "http://"))
	with := object{"dial_timeout": "3s", "endpoint": object{"toolkit": object{"host": "tools.internal", "port": 8811, "transport": "tcp", "protocol": "mcp", "path": "/mcp"}}}
	if _, failed := plugintest.Check(t.Context(), t, plugintest.Start(t, "./cmd/serve", venue), "mcp", object{"ping": object{"endpoint": "toolkit"}}, with); failed != "" {
		t.Fatal(failed)
	}
	if got := <-hosts; got != "tools.internal:8811" {
		t.Errorf("the server is asked for %q", got)
	}
}

func TestThePluginAnswersAnErrorWhenNothingWasObserved(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", plugintest.NewVenue("venue shell does not serve forward"))
	ping := object{"ping": object{"endpoint": "toolkit"}}
	udp := at(t, "127.0.0.1:1", "mcp")
	udp["endpoint"].(object)["toolkit"].(object)["transport"] = "udp"
	for name, c := range map[string]struct {
		verb  string
		input object
		with  object
		want  string
	}{
		"no forward":        {"mcp", ping, at(t, "127.0.0.1:1", "mcp"), "invalid: venue shell does not serve forward"},
		"no such endpoint":  {"mcp", ping, nil, "invalid: no endpoint \"toolkit\""},
		"an http endpoint":  {"mcp", ping, at(t, "127.0.0.1:1", "http"), "invalid: the endpoint \"toolkit\""},
		"a udp endpoint":    {"mcp", ping, udp, "invalid: the endpoint \"toolkit\""},
		"another verb":      {"other", ping, at(t, "127.0.0.1:1", "mcp"), "invalid: "},
		"another operation": {"mcp", object{"servers": object{}}, at(t, "127.0.0.1:1", "mcp"), "invalid: check input: #McpCheck: "},
	} {
		if seen, failed := plugintest.Check(t.Context(), t, plugin, c.verb, c.input, c.with); !strings.HasPrefix(failed, c.want) {
			t.Errorf("%s: observed %+v, error %q, want %q", name, seen, failed, c.want)
		}
	}
}
