package mcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opencharly/sdk/plugintest"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

const reports = `{"command":[
 {"word":"box","path":"new project","summary":"Boxes.","description":"Make a project.","argument":{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false},"deadline":"1m","mutates":false},
 {"word":"mcp","path":"serve","summary":"This.","description":"This.","argument":{"type":"object"},"deadline":"1m","mutates":false},
 {"word":"mcp","namespace":"new-strata","summary":"Theirs.","description":"Theirs.","argument":{"type":"object"},"deadline":"1m","mutates":false},
 {"word":"stop","summary":"Stop a deployment.","description":"Stop a deployment.","argument":{"type":"object"},"deadline":"1m","mutates":true},
 {"word":"new_strata","path":"status","summary":"Look.","description":"Look.","argument":{"type":"object"},"deadline":"1m","mutates":true},
 {"word":"status","namespace":"new-strata","summary":"Wait.","description":"Wait.","argument":{"type":"object"},"deadline":"1m","mutates":false},
 {"word":"unpack","summary":"Unpack.","description":"Unpack.","argument":{"type":"object","properties":{"in_directory":{"type":"integer"}}},"deadline":"1m","mutates":false}]}`

// core has the commands of reports. `new-strata.status` runs until its call ends, and then says so on ended.
type core struct {
	pb.UnimplementedCharlyServer
	refusal        string // of get, or none
	started, ended chan string
}

func (c core) Get(_ context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	if c.refusal != "" {
		return nil, callerror.Errorf("denied", "%s", c.refusal)
	}
	if string(in.GetGet()) != `{"command":{}}` {
		return nil, callerror.Errorf("invalid", "get %s", in.GetGet())
	}
	return &pb.GetOutput{Get: []byte(reports)}, nil
}

func (c core) Run(stream pb.Charly_RunServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	var header spec.CallHeader
	if err := json.Unmarshal(first.GetHeaderJson(), &header); err != nil {
		return err
	}
	status := 0
	switch header.Key {
	case "subcommand:new-strata.status":
		c.started <- string(header.Key)
		<-stream.Context().Done()
		c.ended <- string(header.Key)
		return stream.Context().Err()
	case "subcommand:stop":
		status = 3
	}
	said := base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "%s %s\n", header.Key, first.GetInputJson()))
	for _, frame := range []string{`{"chunk":{"stream":"stderr","data":"` + said + `"}}`, fmt.Sprintf(`{"exit":{"exit_status":%d}}`, status)} {
		if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(frame)}); err != nil {
			return err
		}
	}
	return nil
}

// typed is `charly mcp serve`, as core starts it for somebody at a terminal.
type typed struct {
	stdin          io.WriteCloser
	stdout, stderr *bufio.Reader
	exit           chan string // how it ended: its status, or the error of the call
	stop           context.CancelFunc
}

func terminal(t *testing.T, plugin pb.CharlyClient, arguments string) typed {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(stop)
	stream, err := plugin.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	if err := stream.Send(&pb.TerminalFrame{
		InputJson:  []byte(`{"config":{"serve":` + arguments + `},"directory":"/work","format":"json"}`),
		HeaderJson: []byte(`{"call_id":"` + id + `","key":"subcommand:mcp","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`),
		CallId:     id,
	}); err != nil {
		t.Fatal(err)
	}
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	errRead, errWrite := io.Pipe()
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, err := inRead.Read(buffer)
			if err != nil {
				_ = stream.CloseSend()
				return
			}
			_ = stream.Send(&pb.TerminalFrame{StreamJson: fmt.Appendf(nil, `{"chunk":{"stream":"stdin","data":%q}}`, base64.StdEncoding.EncodeToString(buffer[:n]))})
		}
	}()
	exit := make(chan string, 1)
	go func() {
		defer func() { _, _ = outWrite.Close(), errWrite.Close() }()
		for {
			frame, err := stream.Recv()
			if err != nil {
				exit <- err.Error()
				return
			}
			var m struct {
				Chunk *struct {
					Stream string
					Data   []byte
				}
				Exit *struct {
					Status int `json:"exit_status"`
				}
			}
			if err := json.Unmarshal(frame.GetStreamJson(), &m); err != nil {
				exit <- err.Error()
				return
			}
			switch {
			case m.Exit != nil:
				exit <- fmt.Sprint(m.Exit.Status)
				return
			case m.Chunk != nil && m.Chunk.Stream == "stdout":
				_, _ = outWrite.Write(m.Chunk.Data)
			case m.Chunk != nil:
				_, _ = errWrite.Write(m.Chunk.Data)
			}
		}
	}()
	return typed{inWrite, bufio.NewReader(outRead), bufio.NewReader(errRead), exit, stop}
}

// within is what comes from c, in less time than a call of the test has.
func within(t *testing.T, what string, c <-chan string) string {
	t.Helper()
	select {
	case got := <-c:
		return got
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: nothing in 20 s", what)
		return ""
	}
}

func connect(t *testing.T, by mcp.Transport) *mcp.ClientSession {
	t.Helper()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "agent"}, nil).Connect(t.Context(), by, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// started starts the command and connects a client to it, on stdio or over HTTP.
func started(t *testing.T, host core, stdio bool) (*mcp.ClientSession, typed) {
	t.Helper()
	plugin := plugintest.Start(t, "./cmd/serve", host)
	if stdio {
		command := terminal(t, plugin, `{"stdio":true,"listen":"127.0.0.1:0","path":"/mcp"}`)
		return connect(t, &mcp.IOTransport{Reader: io.NopCloser(command.stdout), Writer: command.stdin}), command
	}
	command := terminal(t, plugin, `{"stdio":false,"listen":"127.0.0.1:0","path":"/tools"}`)
	line, err := command.stderr.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	_, url, _ := strings.Cut(strings.TrimSpace(line), " at ")
	if !strings.HasSuffix(url, "/tools") {
		t.Fatalf("the server says %q", line)
	}
	return connect(t, &mcp.StreamableClientTransport{Endpoint: url, DisableStandaloneSSE: true}), command
}

// hint is what the server says about a tool: that it is destructive or not, or nothing.
func hint(tool *mcp.Tool) string {
	if tool.Annotations == nil {
		return "-"
	}
	return fmt.Sprint(*tool.Annotations.DestructiveHint)
}

func TestTheCommandsOfCharlyAreTools(t *testing.T) {
	for name, stdio := range map[string]bool{"stdio": true, "http": false} {
		t.Run(name, func(t *testing.T) {
			client, _ := started(t, core{}, stdio)
			var tools []string
			for tool, err := range client.Tools(t.Context(), nil) {
				if err != nil {
					t.Fatal(err)
				}
				tools = append(tools, fmt.Sprintf("%s %s %q", tool.Name, hint(tool), tool.Description))
				schema := tool.InputSchema.(map[string]any)
				properties := schema["properties"].(map[string]any)
				if tool.Name == "unpack" { // it has an argument of that name
					if at, _ := json.Marshal(properties["in_directory"]); string(at) != `{"type":"integer"}` {
						t.Errorf("unpack takes the in_directory %s", at)
					}
					continue
				}
				if at, _ := json.Marshal(properties["in_directory"]); string(at) != `{"description":"The directory the command runs in: an absolute path, or one relative to the directory the server was started in, which is the default.","type":"string"}` {
					t.Errorf("%s takes the in_directory %s", tool.Name, at)
				}
				delete(properties, "in_directory")
				if tool.Name == "box_new_project" {
					if got, _ := json.Marshal(schema); string(got) != `{"additionalProperties":false,"properties":{"name":{"type":"string"}},"required":["name"],"type":"object"}` {
						t.Errorf("of its command it takes %s", got)
					}
				}
			}
			want := `box_new_project - "Boxes.\n\nMake a project." new-strata.mcp - "Theirs." new-strata.status - "Wait." new-strata_status true "Look." stop true "Stop a deployment." unpack - "Unpack."`
			if got := strings.Join(tools, " "); got != want {
				t.Errorf("the tools are\n%s, want\n%s", got, want)
			}
			for _, c := range []struct {
				tool      string
				arguments map[string]any
				says      string
				failed    bool
			}{
				{"new-strata_status", nil, `subcommand:new_strata {"config":{"status":{}},"directory":"/work","format":"json"}` + "\n", false},
				{"box_new_project", map[string]any{"name": "shop"}, `subcommand:box {"config":{"new project":{"name":"shop"}},"directory":"/work","format":"json"}` + "\n", false},
				{"stop", nil, `subcommand:stop {"config":{},"directory":"/work","format":"json"}` + "\nsubcommand:stop ended with status 3\n", true},
				{"box_new_project", map[string]any{"name": "shop", "in_directory": "/srv"}, `subcommand:box {"config":{"new project":{"name":"shop"}},"directory":"/srv","format":"json"}` + "\n", false},
				{"new-strata_status", map[string]any{"in_directory": "../other"}, `subcommand:new_strata {"config":{"status":{}},"directory":"/other","format":"json"}` + "\n", false},
				{"unpack", map[string]any{"in_directory": 7}, `subcommand:unpack {"config":{"in_directory":7},"directory":"/work","format":"json"}` + "\n", false},
			} {
				answer, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.arguments})
				if err != nil {
					t.Fatal(err)
				}
				if got := answer.Content[0].(*mcp.TextContent).Text; got != c.says || answer.IsError != c.failed {
					t.Errorf("%s with %v answers %q, failed %t; want %q, %t", c.tool, c.arguments, got, answer.IsError, c.says, c.failed)
				}
			}
		})
	}
}

// TestADirectoryIsAPath: a directory that is no text is refused, and the command is not started in another one.
func TestADirectoryIsAPath(t *testing.T) {
	client, _ := started(t, core{}, true)
	_, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "stop", Arguments: map[string]any{"in_directory": 7}})
	if err == nil || !strings.Contains(err.Error(), "in_directory: 7 is no path") {
		t.Errorf("the tool answers %v", err)
	}
}

// TestNoCommandOutlivesWhoAskedForIt: a command that a tool started ends with the client, with the request and with
// the server.
func TestNoCommandOutlivesWhoAskedForIt(t *testing.T) {
	for name, c := range map[string]struct {
		stdio bool
		leave func(command typed, cancel context.CancelFunc)
		exit  string
	}{
		"the client on stdio leaves":    {true, func(command typed, _ context.CancelFunc) { _ = command.stdin.Close() }, "0"},
		"the request is cancelled":      {true, func(_ typed, cancel context.CancelFunc) { cancel() }, ""},
		"a request on http is dropped":  {false, func(_ typed, cancel context.CancelFunc) { cancel() }, ""},
		"core ends the server on stdio": {true, func(command typed, _ context.CancelFunc) { command.stop() }, "canceled"},
		"core ends the server on http":  {false, func(command typed, _ context.CancelFunc) { command.stop() }, "canceled"},
	} {
		t.Run(name, func(t *testing.T) {
			host := core{started: make(chan string, 1), ended: make(chan string, 1)}
			client, command := started(t, host, c.stdio)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() { _, _ = client.CallTool(ctx, &mcp.CallToolParams{Name: "new-strata.status"}) }()
			within(t, "the start of the command", host.started)
			c.leave(command, cancel)
			within(t, "the end of the command", host.ended)
			if c.exit != "" {
				if got := within(t, "the end of the server", command.exit); !strings.Contains(strings.ToLower(got), c.exit) {
					t.Errorf("the server ended with %q, want %q", got, c.exit)
				}
			}
		})
	}
}

// TestThePathOfTheServerIsNoPattern: a path is what somebody typed, and the server is there alone.
func TestThePathOfTheServerIsNoPattern(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", core{})
	for path, url := range map[string]string{"/a b": "/a%20b", "/{x}": "/%7Bx%7D", "/mcp/{": "/mcp/%7B"} {
		command := terminal(t, plugin, `{"stdio":false,"listen":"127.0.0.1:0","path":"`+path+`"}`)
		line, err := command.stderr.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		_, at, _ := strings.Cut(strings.TrimSpace(line), " at ")
		if !strings.HasSuffix(at, url) {
			t.Errorf("%s: the server says %q", path, line)
			continue
		}
		connect(t, &mcp.StreamableClientTransport{Endpoint: at, DisableStandaloneSSE: true})
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, strings.TrimSuffix(at, url)+"/other", nil)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = answer.Body.Close()
		if answer.StatusCode != http.StatusNotFound {
			t.Errorf("%s: /other answers %s", path, answer.Status)
		}
	}
}

// TestAPageInABrowserReachesNoTool: the server has no password, so a page of another origin gets no answer, neither
// under its own origin nor under a name of its own for the loopback address.
func TestAPageInABrowserReachesNoTool(t *testing.T) {
	command := terminal(t, plugintest.Start(t, "./cmd/serve", core{}), `{"stdio":false,"listen":"127.0.0.1:0","path":"/mcp"}`)
	line, err := command.stderr.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	_, at, _ := strings.Cut(strings.TrimSpace(line), " at ")
	const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	for who, c := range map[string]struct {
		host, origin string
		want         int
	}{
		"an agent":                       {"", "", http.StatusOK},
		"a page of another origin":       {"", "http://evil.example", http.StatusForbidden},
		"a page whose name is this host": {"evil.example", "http://evil.example", http.StatusForbidden},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, at, strings.NewReader(hello))
		if err != nil {
			t.Fatal(err)
		}
		request.Host = c.host
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if c.origin != "" {
			request.Header.Set("Origin", c.origin)
		}
		answer, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = answer.Body.Close()
		if answer.StatusCode != c.want {
			t.Errorf("%s is answered %s, want %d", who, answer.Status, c.want)
		}
	}
}

// TestACallMayLeaveTheArgumentsOut: the client of go-sdk always sends them, and another need not.
func TestACallMayLeaveTheArgumentsOut(t *testing.T) {
	command := terminal(t, plugintest.Start(t, "./cmd/serve", core{}), `{"stdio":true,"listen":"127.0.0.1:0","path":"/mcp"}`)
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"new-strata_status"}}`,
	} {
		if _, err := io.WriteString(command.stdin, message+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	var answer string
	for range 2 {
		line, err := command.stdout.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		answer = line
	}
	if !strings.Contains(answer, `subcommand:new_strata`) || strings.Contains(answer, `"isError":true`) {
		t.Errorf("the tool answers %s", answer)
	}
}

func TestArgumentsThatAreNoObjectStartNoCommand(t *testing.T) {
	client, _ := started(t, core{}, true)
	answer, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "box_new_project", Arguments: []string{"shop"}})
	if err == nil {
		t.Errorf("the tool answers %+v", answer)
	}
}

func TestAServerWithoutCommandsIsAnError(t *testing.T) {
	command := terminal(t, plugintest.Start(t, "./cmd/serve", core{refusal: "no store here"}), `{"stdio":true,"listen":"127.0.0.1:0","path":"/mcp"}`)
	said, _ := io.ReadAll(command.stderr)
	if got := within(t, "the server", command.exit); got != "1" || !strings.Contains(string(said), "no store here") {
		t.Errorf("it ended with %s and says %q", got, said)
	}
}

func TestAnAddressInUseIsAnError(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", core{})
	first := terminal(t, plugin, `{"stdio":false,"listen":"127.0.0.1:0","path":"/mcp"}`)
	line, err := first.stderr.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address := strings.TrimSuffix(strings.TrimSpace(line[strings.Index(line, "http://")+len("http://"):]), "/mcp")
	second := terminal(t, plugin, `{"stdio":false,"listen":"`+address+`","path":"/mcp"}`)
	said, _ := io.ReadAll(second.stderr)
	if got := within(t, "the second server", second.exit); got != "1" || !strings.Contains(string(said), "address already in use") {
		t.Errorf("it ended with %s and says %q", got, said)
	}
}
