package workbench

import "runtime"

// mcpVia is how an MCP client reaches Motty: through the running Motty's
// HTTP service, or a server the client starts on its own (motty mcp-serve).
// The MCP page shows the configuration of one of them at a time.
type mcpVia uint8

const (
	mcpViaHTTP mcpVia = iota
	mcpViaStdio
)

var mcpViaChoices = [...]mcpVia{mcpViaHTTP, mcpViaStdio}

func (state *State) mcpViaLabel(via mcpVia) string {
	m := state.messages.AISettings
	if state.mcpViaShort {
		if via == mcpViaStdio {
			return m.MCPViaStdioShort
		}
		return m.MCPViaHTTPShort
	}
	if via == mcpViaStdio {
		return m.AgentsTitle
	}
	return m.MCPHTTPTitle
}

func (state *State) mcpViaDescription(via mcpVia) string {
	m := state.messages.AISettings
	if via == mcpViaStdio {
		if runtime.GOOS == "darwin" {
			return m.AgentsDescription + "\n" + m.AgentMacUpgrade
		}
		return m.AgentsDescription
	}
	return m.MCPHTTPDescription
}
