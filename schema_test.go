package mcp

import (
	"testing"

	"github.com/opencharly/sdk/plugintest"
)

func TestTheSchemaTakesOneOperation(t *testing.T) {
	plugintest.Schema(t, map[string]map[string]bool{"#McpCheck": {
		`{ping: {endpoint: "toolkit"}}`:                                                     true,
		`{tool: {endpoint: "toolkit"}}`:                                                     true,
		`{tool: {endpoint: "toolkit", name: "read_file"}}`:                                  true,
		`{call: {endpoint: "toolkit", tool: "read_file"}}`:                                  true,
		`{call: {endpoint: "toolkit", tool: "read_file", config: {path: "/etc/hostname"}}}`: true,
		`{ping: {}}`: false,
		`{ping: {endpoint: "toolkit", name: "read_file"}}`:                 false,
		`{call: {endpoint: "toolkit"}}`:                                    false,
		`{call: {endpoint: "toolkit", tool: "read_file", config: "path"}}`: false,
		`{ping: {endpoint: "toolkit"}, tool: {endpoint: "toolkit"}}`:       false,
		`{ping: {endpoint: "toolkit"}, phase: "ready"}`:                    false,
		`{method: "ping"}`: false,
		`{}`:               false,
	}})
}

func TestTheVerbNeedsForwardAlone(t *testing.T) {
	plugintest.Schema(t, map[string]map[string]bool{"#McpAccess": {
		`["forward"]`:         true,
		`["forward", "exec"]`: false,
		`[]`:                  false,
	}})
}

func TestTheArgumentsOfServe(t *testing.T) {
	plugintest.Schema(t, map[string]map[string]bool{"#McpSubcommand.serve.argument": {
		`{}`:                                     true,
		`{stdio: true}`:                          true,
		`{listen: "0.0.0.0:80", path: "/tools"}`: true,
		`{path: "tools"}`:                        false,
		`{read_only: true}`:                      false,
	}})
}
