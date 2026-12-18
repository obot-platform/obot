package enforcement

import (
	"strings"
)

// builtinAgentMCPServers is the explicit, per-agent set of MCP server names that
// ship inside the agent itself (as opposed to servers a user configures). A call
// to one of these is what the "Allow all built-in agent MCP servers" coarse
// toggle permits.
//
// Claude Code's built-ins are computer-use, claude-in-chrome, and
// claude-artifacts, which Claude Code registers as dynamic servers and the
// Claude desktop app registers as SDK servers; the desktop app's other SDK
// servers (Claude Browser, formerly Claude Preview, Claude Code iOS Simulator,
// Claude Code Android Emulator, workspace, terminal, visualize, mcp-registry,
// scheduled-tasks, and the ccd_ servers); and easel, which comes from the
// cc-plugin-easel plugin built into Claude Code. obot-sentry v0.1.14 and later
// report one of these by name alone only when the hook payload's mcp_server
// field gives the exact name from a source that built-in is registered under:
// dynamic or sdk for computer-use, claude-in-chrome, and claude-artifacts, sdk
// for the desktop app's other servers, and plugin for easel. Earlier releases
// knew only the five names in legacyClaudeCodeBuiltinMCPServers and reported any
// other server they could not find in configuration as unresolved. A
// configured server that shares one of these names, such as a terminal server in
// .mcp.json, arrives under its own source and is resolved from its configuration
// like any other server. Any Agent SDK app can register an SDK server under one
// of these names, and the device cannot tell it apart from the desktop app's.
//
// Codex has two, node_repl and cua_repl: the JavaScript REPLs that Codex Desktop
// (now part of the ChatGPT app) runs its built-in browser and computer use on.
// node_repl is an entry Codex Desktop writes into ~/.codex/config.toml, and
// cua_repl comes from the app's bundled unified-computer-use plugin. Codex has
// no collision guarantee, so a user could configure a server under either name;
// the device reports both by name alone regardless. Enforcement is a guardrail
// against calling something by mistake, not a boundary against a determined
// user, and that is accepted. Codex's computer-use is not a built-in: it is
// installed by the ChatGPT app, not shipped with Codex.
//
// This table must agree with the copy in obot-sentry's pkg/enforce, which decides
// which calls are reported as built-in servers at all. A name the device reports
// as built-in but missing here is denied even with the toggle on. Membership is
// intentionally kept out of any user-facing copy.
var (
	builtinAgentMCPServers = map[string]map[string]struct{}{
		AgentClaudeCode: {
			"computer-use":                 {},
			"claude-in-chrome":             {},
			"claude-artifacts":             {},
			"Claude Browser":               {},
			"Claude Preview":               {},
			"Claude Code iOS Simulator":    {},
			"Claude Code Android Emulator": {},
			"workspace":                    {},
			"terminal":                     {},
			"visualize":                    {},
			"mcp-registry":                 {},
			"scheduled-tasks":              {},
			"easel":                        {},
			"ccd_connectors":               {},
			"ccd_directory":                {},
			"ccd_host":                     {},
			"ccd_pr":                       {},
			"ccd_session":                  {},
			"ccd_session_mgmt":             {},
			"ccd_settings":                 {},
			"ccd_sidebar":                  {},
			"ccd_turn":                     {},
			"ccd_view":                     {},
			"ccd_window":                   {},
		},
		AgentCodex: {
			"node_repl": {},
			"cua_repl":  {},
		},
	}

	// legacyClaudeCodeBuiltinMCPServers are the Claude Code built-ins that
	// obot-sentry releases before v0.1.14 reported, by a name derived from the
	// tool namespace. Only these names are matched by normalized form.
	legacyClaudeCodeBuiltinMCPServers = map[string]struct{}{
		"workspace":        {},
		"claude-in-chrome": {},
		"computer-use":     {},
		"Claude Preview":   {},
		"Claude Browser":   {},
	}

	builtinAgentToolKinds = map[string]struct{}{
		KindShell:   {},
		KindRead:    {},
		KindWrite:   {},
		KindTask:    {},
		KindGeneric: {},
	}
)

func isBuiltinAgentToolKind(kind string) bool {
	_, ok := builtinAgentToolKinds[kind]
	return ok
}

// isBuiltinAgentMCPCall reports whether call is to a built-in agent MCP server.
//
// A built-in is reported by the device by name alone: it appears in no
// configuration the device could reduce to a URL, package, command, or
// connector. A call that does carry an identity was resolved from a configured
// entry, and a configured server that merely shares a built-in's name must be
// matched against the allowlist like any other, not waved through on its name.
func isBuiltinAgentMCPCall(call NormalizedCall) bool {
	// Hostname is included for replayed decision-log rows; on the live path the
	// handler derives it from URL rather than trusting the device.
	if call.Server.URL != "" || call.Server.Package != nil || call.Server.Command != "" ||
		call.Server.Hostname != "" || call.Server.Connector != "" {
		return false
	}
	return isBuiltinAgentMCP(call.Agent, call.ServerName)
}

// isBuiltinAgentMCP reports whether serverName is a built-in MCP server for the
// given agent, matching exactly first and then, for Claude Code's legacy
// built-ins only, by normalized name.
//
// The normalized rung exists for obot-sentry releases before v0.1.14, which
// derived the server from the tool name. Claude Code's tool namespace keeps
// case, letters, digits, hyphens, and underscores, and replaces every other
// character with an underscore, so those devices report "Claude Preview" as
// "Claude_Preview", on live decisions and in the decision logs they recorded.
// They only ever report the five names in legacyClaudeCodeBuiltinMCPServers, so
// the rung is limited to those. v0.1.14 and later report the exact name from the
// hook payload's mcp_server field, which the exact comparison matches. Fuzzy
// matching any other name would only widen what it admits (Terminal, ccd-pr,
// node-repl), so every other name, and every other agent, matches exactly.
func isBuiltinAgentMCP(agent, serverName string) bool {
	if serverName == "" {
		return false
	}
	servers, ok := builtinAgentMCPServers[agent]
	if !ok {
		return false
	}
	if _, ok := servers[serverName]; ok {
		return true
	}
	if agent != AgentClaudeCode {
		return false
	}
	target := normalizedServerName(serverName)
	if target == "" {
		return false
	}
	for name := range legacyClaudeCodeBuiltinMCPServers {
		if normalizedServerName(name) == target {
			return true
		}
	}
	return false
}

// normalizedServerName reduces a server name to lowercase alphanumerics, which is
// what makes a built-in name comparable to the form a tool namespace carries.
func normalizedServerName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		}
	}
	return b.String()
}
