package mcp

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/opencharly/spec/proc"
)

// calls runs the charly commands of a server and can stop all of them. A request's own
// context does not do that: the MCP library waits for running calls when a client disconnects.
type calls struct {
	ctx    context.Context
	cancel context.CancelFunc
	grace  time.Duration
	active sync.RWMutex // read-held by each running command
}

func newCalls(ctx context.Context) *calls {
	c := &calls{grace: proc.CallGrace}
	c.ctx, c.cancel = context.WithCancel(ctx)
	return c
}

// stop ends every running command and returns once their processes are gone. A command that
// has not started by then never does.
func (c *calls) stop() {
	c.cancel()
	c.active.Lock()
	defer c.active.Unlock()
}

// run executes `charly <argv…>`. Stopping it stops the processes it started as well (D-PROTO-8).
func (c *calls) run(ctx context.Context, bin string, argv []string) (stdout, stderr string, err error) {
	c.active.RLock()
	defer c.active.RUnlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.ctx, cancel)()

	cmd := exec.CommandContext(ctx, bin, argv...)
	cmd.Env = childCharlyEnv()
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = proc.Bind(cmd, c.grace).Run()
	return outBuf.String(), errBuf.String(), err
}

// hangUpReader calls hangUp when its input ends: on stdio, that is the client leaving.
type hangUpReader struct {
	io.ReadCloser
	hangUp func()
}

func (r hangUpReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil {
		r.hangUp()
	}
	return n, err
}
