package mcp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serveHelperEnv makes the test binary act as `charly mcp serve <its value>`, so the tests below
// disconnect from, and signal, a real server process.
const serveHelperEnv = "PLUGIN_MCP_TEST_SERVE"

func TestMain(m *testing.M) {
	if args := os.Getenv(serveHelperEnv); args != "" {
		os.Exit(cliMain(append([]string{"serve"}, strings.Fields(args)...)))
	}
	os.Exit(m.Run())
}

// fakeCharly answers __cli-model with one command, `slow`, and runs `slow` as a command with a
// nested process. Both write their process id and then outlast every test.
const fakeCharly = `#!/bin/sh
if [ "$1" = __cli-model ]; then
	echo '{"version":"test","leaves":[{"path":"slow"}]}'
	exit 0
fi
sh -c 'echo $$ > "$PID_DIR/nested.tmp"; mv "$PID_DIR/nested.tmp" "$PID_DIR/nested"; exec sleep 300' &
echo $$ > "$PID_DIR/command.tmp"; mv "$PID_DIR/command.tmp" "$PID_DIR/command"
wait
`

// testServer is a running server process and the directory its fake charly writes to.
type testServer struct {
	*exec.Cmd
	dir    string
	stdin  io.WriteCloser
	stdout *bufio.Reader
	exited chan error
	pids   map[string]int
}

func startServer(t *testing.T, args string) *testServer {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "charly")
	if err := os.WriteFile(bin, []byte(fakeCharly), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{Cmd: exec.Command(self), dir: dir, exited: make(chan error, 1), pids: map[string]int{}}
	s.Env = append(os.Environ(), serveHelperEnv+"="+args, "CHARLY_BIN="+bin, "PID_DIR="+dir)
	if s.stdin, err = s.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := s.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.stdout = bufio.NewReader(out)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.Process.Kill()
		for _, pid := range s.pids {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return s
}

func (s *testServer) send(t *testing.T, msg string) {
	t.Helper()
	if _, err := fmt.Fprintln(s.stdin, msg); err != nil {
		t.Fatal(err)
	}
}

// initialize opens the MCP session over stdio.
func (s *testServer) initialize(t *testing.T) {
	t.Helper()
	s.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	if _, err := s.stdout.ReadString('\n'); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	s.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

// drain reads stdout to its end and then reaps the server.
func (s *testServer) drain() {
	go func() {
		_, _ = io.Copy(io.Discard, s.stdout)
		s.exited <- s.Wait()
	}()
}

// awaitSlowCall returns once both processes of a call to `slow` run.
func (s *testServer) awaitSlowCall(t *testing.T) {
	t.Helper()
	for _, name := range []string{"command", "nested"} {
		eventually(t, name+" process to start", func() bool {
			raw, err := os.ReadFile(filepath.Join(s.dir, name))
			if err != nil {
				return false
			}
			s.pids[name], err = strconv.Atoi(strings.TrimSpace(string(raw)))
			return err == nil
		})
	}
}

// startSlowCall starts a stdio server and a call to `slow` on it.
func startSlowCall(t *testing.T) *testServer {
	t.Helper()
	s := startServer(t, "--stdio")
	s.initialize(t)
	s.drain()
	s.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)
	s.awaitSlowCall(t)
	return s
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(stopDeadline)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited %s in vain for the %s", stopDeadline, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stopDeadline bounds every wait here; the fake command itself outlasts it many times over.
const stopDeadline = 20 * time.Second

// alive reports whether a process still runs. A dead one stays listed, in state Z, until its
// parent collects it.
func alive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	state := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	return len(state) > 0 && state[0] != "Z" && state[0] != "X"
}

// requireStopped asserts that the server ended cleanly and took the call's processes with it.
func (s *testServer) requireStopped(t *testing.T) {
	t.Helper()
	select {
	case err := <-s.exited:
		if err != nil {
			t.Errorf("the server ended with %v", err)
		}
	case <-time.After(stopDeadline):
		t.Errorf("the server still runs %s later", stopDeadline)
	}
	// A kill is sent before the server ends and takes effect a moment later.
	for name, pid := range s.pids {
		eventually(t, name+" process to end", func() bool { return !alive(pid) })
	}
}

func TestServeStdio_ClientDisconnectStopsRunningCall(t *testing.T) {
	s := startSlowCall(t)
	if err := s.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	s.requireStopped(t)
}

func TestServeStdio_SignalStopsRunningCall(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			s := startSlowCall(t)
			if err := s.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			s.requireStopped(t)
		})
	}
}

func TestServeHTTP_SignalStopsRunningCall(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	s := startServer(t, "--listen "+addr)
	s.drain()
	var session *mcp.ClientSession
	eventually(t, "HTTP server to accept a session", func() bool {
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
		session, err = client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp"}, nil)
		return err == nil
	})
	go func() { _, _ = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "slow"}) }()
	s.awaitSlowCall(t)
	if err := s.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	s.requireStopped(t)
}

// A command that ignores the request to stop is killed, with what it started, after the grace.
func TestCalls_StopKillsWhatOutlastsTheGrace(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "charly")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntrap '' TERM\n"+strings.TrimPrefix(fakeCharly, "#!/bin/sh\n")), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PID_DIR", dir)
	running := newCalls(t.Context())
	running.grace = 200 * time.Millisecond
	s := &testServer{dir: dir, exited: make(chan error, 1), pids: map[string]int{}}
	go func() { _, _, _ = running.run(t.Context(), bin, []string{"slow"}) }()
	s.awaitSlowCall(t)
	running.stop()
	s.exited <- nil
	s.requireStopped(t)
}
