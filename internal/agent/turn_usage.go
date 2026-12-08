package agent

import (
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// turnUsage accumulates what one turn actually used: the skills the skill tool
// loaded, and the MCP servers whose tools ran. It lives for the whole turn (one
// RunLoop) and is stamped onto each assistant message, so the last message of a
// turn carries everything the turn reached for — even what was loaded several
// steps earlier.
//
// Only executed calls count. A skill the plan matcher named but the agent never
// loaded, or an MCP server offered and never called, is not usage and never
// appears here. (The process-resource figure a turn reports is a different
// thing: see LoopRunner.TurnResources.)
type turnUsage struct {
	skillSeen map[string]bool
	skills    []string
	mcpSeen   map[string]bool
	mcp       []string
}

func newTurnUsage() *turnUsage {
	return &turnUsage{
		skillSeen: make(map[string]bool),
		mcpSeen:   make(map[string]bool),
	}
}

// observe records one tool call that completed without error. A denied call
// never ran, so it is skipped here even when its result carries a title.
func (u *turnUsage) observe(name string, result tool.Result, reg *tool.Registry) {
	if u == nil || result.Denied {
		return
	}
	switch {
	case name == "skill":
		// The skill tool only marks a body it actually handed over; a refusal
		// (unknown name, denied skill, missing env) returns no loaded flag.
		if loaded, _ := result.Metadata["loaded"].(bool); !loaded {
			return
		}
		if n, _ := result.Metadata["name"].(string); n != "" {
			u.addSkill(n)
		}
	case strings.HasPrefix(name, "mcp_"):
		// The server name is the MCP tool's own, not a parse of the id: server
		// names may contain underscores, so "mcp_<server>_<tool>" cannot be
		// split reliably.
		info, ok := reg.Get(name).(tool.MCPToolInfo)
		if !ok || info.MCPServer() == "" {
			return
		}
		u.addMCP(info.MCPServer())
	}
}

func (u *turnUsage) addSkill(name string) {
	if u.skillSeen[name] {
		return
	}
	u.skillSeen[name] = true
	u.skills = append(u.skills, name)
}

func (u *turnUsage) addMCP(server string) {
	if u.mcpSeen[server] {
		return
	}
	u.mcpSeen[server] = true
	u.mcp = append(u.mcp, server)
}

// skillsUsed returns a detached copy, nil when the turn loaded none.
func (u *turnUsage) skillsUsed() []string {
	if u == nil {
		return nil
	}
	return append([]string(nil), u.skills...)
}

// mcpServersUsed returns a detached copy, nil when the turn called none.
func (u *turnUsage) mcpServersUsed() []string {
	if u == nil {
		return nil
	}
	return append([]string(nil), u.mcp...)
}
