package workbench

import (
	"strings"

	"motty/internal/ai/mcp"
)

// setMCPEndpoint tells a window where external agents can reach it, for the
// settings page to show. The hub knows the server's URL; the window keeps
// host:port and adds the scheme and path itself, so the URL is cut down to that
// here. It is safe from any goroutine.
func (state *State) setMCPEndpoint(url, remoteURL, token, err string) {
	addr := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), mcp.Path)
	remoteAddr := strings.TrimSuffix(strings.TrimPrefix(remoteURL, "http://"), mcp.Path)
	state.aiPost(func(s *State) {
		if s.ai.mcpAddr != addr || s.ai.mcpRemoteAddr != remoteAddr || s.ai.mcpToken != token {
			s.ai.cfg.copied = aiCopyIdle
		}
		s.ai.mcpAddr, s.ai.mcpRemoteAddr, s.ai.mcpToken, s.ai.mcpError = addr, remoteAddr, token, err
		// Every assistant setting publishes through the hub, including changes
		// made while HTTP is disabled or the endpoint stays the same. Refresh
		// the shared choices without reopening an unused assistant or saving
		// another window's conversation state back into the store.
		s.reloadAISettings()
	})
}
