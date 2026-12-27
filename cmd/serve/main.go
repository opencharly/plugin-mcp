// Command serve runs the plugin as a process of its own, on the descriptors core hands it (D-PROTO-2).
package main

import (
	mcp "github.com/opencharly/plugin-mcp"
	"github.com/opencharly/spec/transport"
)

func main() { transport.Serve(mcp.NewServer()) }
