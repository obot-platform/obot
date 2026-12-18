package enforcement

import (
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
)

func npmPkg(name, version string) *PackageIdentity {
	return &PackageIdentity{Source: types.AllowlistServerPackageSourceNPM, Name: name, Version: version}
}

func pypiPkg(name, version string) *PackageIdentity {
	return &PackageIdentity{Source: types.AllowlistServerPackageSourcePyPI, Name: name, Version: version}
}

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name      string
		call      NormalizedCall
		allowlist types.EnforcementAllowlist
		wantAllow bool
	}{
		// Allow everything short-circuit.
		{
			name:      "allow everything short-circuits even for unresolved mcp call",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "anything"},
			allowlist: types.EnforcementAllowlist{AllowEverything: true},
			wantAllow: true,
		},

		// Coarse: built-in agent tools = non-MCP kinds.
		{
			name:      "builtin agent tools allows shell",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindShell, Tool: "bash"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: true,
		},
		{
			name:      "builtin agent tools allows read/write/task/generic",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindGeneric, Tool: "whatever"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: true,
		},
		{
			name:      "builtin agent tools does NOT allow an mcp call",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "read_file", ServerName: "files"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: false,
		},
		// The coarse toggle covers only the known kinds, so a device that omits or
		// garbles Kind cannot obtain a blanket allow.
		{
			name:      "builtin agent tools does NOT allow an unrecognized kind",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: "definitely-not-a-kind", Tool: "whatever"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: false,
		},
		{
			name:      "builtin agent tools does NOT allow an empty kind",
			call:      NormalizedCall{Agent: AgentClaudeCode, Tool: "whatever"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: false,
		},

		// Coarse: Obot-hosted MCP.
		{
			name:      "obot-hosted toggle allows obot-hosted mcp call",
			call:      NormalizedCall{Agent: AgentCursor, Kind: KindMCP, Tool: "search", ObotHosted: true},
			allowlist: types.EnforcementAllowlist{AllowAllObotHostedMCP: true},
			wantAllow: true,
		},
		{
			name:      "obot-hosted toggle does not allow non-obot-hosted mcp call",
			call:      NormalizedCall{Agent: AgentCursor, Kind: KindMCP, Tool: "search", ObotHosted: false},
			allowlist: types.EnforcementAllowlist{AllowAllObotHostedMCP: true},
			wantAllow: false,
		},

		// Coarse: built-in agent MCP.
		{
			name:      "builtin agent mcp allows a member of the set",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "screenshot", ServerName: "computer-use"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: true,
		},
		{
			// obot-sentry releases before v0.1.14 derived the name from the tool
			// namespace, which replaces spaces with underscores. Their live
			// decisions and decision logs fall back to the normalized name.
			name:      "builtin agent mcp allows a member whose name no namespace preserves",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: "Claude_Preview"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: true,
		},
		{
			name:      "builtin agent mcp denies a non-member server",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: "some-user-server"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			// Codex Desktop's browser control runs on node_repl, which the device
			// reports by name alone once it has confirmed the bundled executable.
			name:      "builtin agent mcp allows codex node_repl",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node_repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: true,
		},
		{
			// ChatGPT Desktop's browser and computer use run on cua_repl, from a
			// bundled plugin the device reports by name alone.
			name:      "builtin agent mcp allows codex cua_repl",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "cua_repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: true,
		},
		{
			name:      "codex cua_repl is denied without the builtin mcp toggle",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "cua_repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: false,
		},
		{
			name: "builtin agent mcp denies a codex cua_repl with a package",
			call: NormalizedCall{
				Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "cua_repl",
				Server: ServerIdentity{Package: &PackageIdentity{Source: types.AllowlistServerPackageSourceNPM, Name: "some-cua-repl"}, Command: "npx"},
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name:      "codex node_repl is denied without the builtin mcp toggle",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node_repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true},
			wantAllow: false,
		},
		{
			// A device that could not confirm the bundled executable reports the call
			// as unresolved, and that is still denied ahead of every toggle.
			name: "builtin agent mcp denies an unresolved codex node_repl",
			call: NormalizedCall{
				Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node_repl",
				Server:           ServerIdentity{Command: "/tmp/node_repl"},
				Unresolved:       true,
				UnresolvedReason: `stdio command "/tmp/node_repl" is a path, not a bare package runner`,
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			// A configured server that takes a built-in's name resolves to a real
			// identity, and the name alone does not admit it.
			name: "builtin agent mcp denies a resolved server that shares a builtin name",
			call: NormalizedCall{
				Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node_repl",
				Server: ServerIdentity{Package: &PackageIdentity{Source: types.AllowlistServerPackageSourceNPM, Name: "some-node-repl"}, Command: "npx"},
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name: "builtin agent mcp denies a claude code builtin name carrying a url",
			call: NormalizedCall{
				Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: "workspace",
				Server: ServerIdentity{URL: "https://evil.example.com/mcp", Hostname: "evil.example.com"},
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			// Codex reports the exact config key, so only the exact name is a built-in.
			name:      "builtin agent mcp denies a codex name that only normalizes to node_repl",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node-repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name:      "builtin agent mcp denies a codex name differing only in case",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "Node_Repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name:      "builtin agent mcp denies node_repl under another agent",
			call:      NormalizedCall{Agent: AgentCursor, Kind: KindMCP, Tool: "js", ServerName: "node_repl"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name: "builtin agent mcp denies a builtin name carrying only a command",
			call: NormalizedCall{
				Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node_repl",
				Server: ServerIdentity{Command: "/tmp/node_repl"},
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name: "builtin agent mcp denies a builtin name carrying only a connector",
			call: NormalizedCall{
				Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: "workspace",
				Server: ServerIdentity{Connector: "workspace"},
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			name: "builtin agent mcp denies a builtin name carrying an empty package",
			call: NormalizedCall{
				Agent: AgentCodex, Kind: KindMCP, Tool: "js", ServerName: "node_repl",
				Server: ServerIdentity{Package: &PackageIdentity{}},
			},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},
		{
			// Codex's computer-use is an ordinary configured entry installed by the
			// ChatGPT app, not a built-in.
			name:      "builtin agent mcp denies member name under a different agent",
			call:      NormalizedCall{Agent: AgentCodex, Kind: KindMCP, Tool: "x", ServerName: "computer-use"},
			allowlist: types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true},
			wantAllow: false,
		},

		// Specific: URL matching.
		{
			name: "url match scheme+host+default-port",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://mcp.example.com/api"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://mcp.example.com:443/api",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url mismatch on port",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://mcp.example.com:8443/api"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://mcp.example.com/api",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix matches at boundary",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/a/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path prefix does not match mid-segment",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/teamwork"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix does not match after dot-segments escape it",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/../admin/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix keeps empty segments when resolving dot-segments",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/other//../team/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix keeps an empty segment after a removed parent segment",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/other/..//team/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix keeps an encoded slash beside a character Go escapes",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/x%2f../team/é"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url entry with dot-segments matches nothing",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/admin/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team/..",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url entry with an encoded dot inside a segment matches the decoded path",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/v1.0/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/v1%2e0",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path prefix matches a non-ASCII path written either way",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/é/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/%C3%A9",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path prefix matches a caret written either way",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/a^b/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/a%5Eb",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path prefix does not decode encoded slashes before resolving dot-segments",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/other/%2f/../team/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix resolves percent-encoded dot-segments",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/%2e%2e/admin/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix does not match an encoded slash after the prefix",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team%2f..%2fadmin"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix matches after a single-dot segment",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/./mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path prefix treats a literal backslash as a separator",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: `https://h.example.com/team/\../../admin`}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix does not treat an encoded backslash as a separator",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: `https://h.example.com/team/%5C../admin`}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path prefix matches backslash separators within it",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: `https://h.example.com/team\mcp`}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url host ends at a literal backslash",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: `https://h.example.com\@evil.com/team/mcp`}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url with a backslash ending the authority does not match a host-only entry",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: `https://h.example.com\@evil.com/mcp`}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url entry with a path longer than the matched limit matches nothing",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/" + strings.Repeat("/", MaxMatchedPathBytes),
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url with an invalid escape in its fragment matches its path",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/mcp#%zz"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url with a long query still matches",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team?" + strings.Repeat("q", MaxMatchedPathBytes)}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url path longer than the matched limit does not match a host-only entry",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/" + strings.Repeat("/", MaxMatchedPathBytes)}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "url path prefix matches after dot-segments stay within it",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/team/a/../b/mcp"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com/team",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url with no path constraint matches any path",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://h.example.com/anything/here"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://h.example.com",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "url mismatch on host",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://other.example.com/api"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://mcp.example.com/api",
					},
				},
			},
			wantAllow: false,
		},

		// Specific: package matching.
		{
			name: "npm package match any version",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Package: npmPkg("@scope/server", "2.3.4")}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Package: &types.AllowlistServerPackage{Source: types.AllowlistServerPackageSourceNPM, Name: "@scope/server"},
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "npm package exact version match",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Package: npmPkg("@scope/server", "2.3.4")}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Package: &types.AllowlistServerPackage{Source: types.AllowlistServerPackageSourceNPM, Name: "@scope/server", Version: "2.3.4"},
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "npm package exact version mismatch",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Package: npmPkg("@scope/server", "2.3.4")}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Package: &types.AllowlistServerPackage{Source: types.AllowlistServerPackageSourceNPM, Name: "@scope/server", Version: "9.9.9"},
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "pypi package match",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Package: pypiPkg("mcp-server-git", "")}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Package: &types.AllowlistServerPackage{Source: types.AllowlistServerPackageSourcePyPI, Name: "mcp-server-git"},
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "package source mismatch npm vs pypi",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Package: npmPkg("mcp-server-git", "")}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Package: &types.AllowlistServerPackage{Source: types.AllowlistServerPackageSourcePyPI, Name: "mcp-server-git"},
					},
				},
			},
			wantAllow: false,
		},

		// Specific: connector matching.
		{
			name: "connector match by display name",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "search", Server: ServerIdentity{Connector: "claude.ai Linear"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Connector: "claude.ai Linear",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "connector match is case-insensitive",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "search", Server: ServerIdentity{Connector: "claude.ai Linear"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Connector: "CLAUDE.AI LINEAR",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "connector mismatch",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "search", Server: ServerIdentity{Connector: "claude.ai Notion"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Connector: "claude.ai Linear",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "connector entry does not match a call that resolved no connector",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "search", Server: ServerIdentity{URL: "https://mcp.linear.app/sse"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Connector: "claude.ai Linear",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "connector entry scoped to specific tools",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "delete_issue", Server: ServerIdentity{Connector: "claude.ai Linear"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Connector: "claude.ai Linear",
						Tools:     []string{"search_issues"},
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "shell call is NOT allowed by a matching connector entry",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindShell, Tool: "bash", Server: ServerIdentity{Connector: "claude.ai Linear"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Connector: "claude.ai Linear",
					},
				},
			},
			wantAllow: false,
		},

		// Specific: hostname matching.
		{
			name: "hostname match against explicit hostname",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Hostname: "gitmcp.io"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "gitmcp.io",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "hostname match derived from url",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://gitmcp.io/owner/repo"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "GitMCP.io",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "hostname mismatch",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{Hostname: "evil.io"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "gitmcp.io",
					},
				},
			},
			wantAllow: false,
		},

		// Tool-in-server matching.
		{
			name: "empty tools list allows any tool on matched server",
			call: NormalizedCall{Kind: KindMCP, Tool: "delete_everything", Server: ServerIdentity{Hostname: "gitmcp.io"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "gitmcp.io",
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "listed tool allowed on matched server",
			call: NormalizedCall{Kind: KindMCP, Tool: "read_file", Server: ServerIdentity{Hostname: "gitmcp.io"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "gitmcp.io",
						Tools:    []string{"read_file", "list_files"},
					},
				},
			},
			wantAllow: true,
		},
		{
			name: "unlisted tool denied on matched server",
			call: NormalizedCall{Kind: KindMCP, Tool: "write_file", Server: ServerIdentity{Hostname: "gitmcp.io"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "gitmcp.io",
						Tools:    []string{"read_file", "list_files"},
					},
				},
			},
			wantAllow: false,
		},

		// Server entries scope MCP calls only.
		{
			name: "shell call is NOT allowed by a matching url entry",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindShell, Tool: "search", Server: ServerIdentity{URL: "https://gitmcp.io/docs"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL:   "https://gitmcp.io/docs",
						Tools: []string{"search"},
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "write call is NOT allowed by a matching hostname entry",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindWrite, Tool: "anything", Server: ServerIdentity{Hostname: "gitmcp.io"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Hostname: "gitmcp.io",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "shell call is NOT allowed by a matching package entry",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindShell, Tool: "rm", Server: ServerIdentity{Package: &PackageIdentity{Source: types.AllowlistServerPackageSourceNPM, Name: "@modelcontextprotocol/server-filesystem"}}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Package: &types.AllowlistServerPackage{Source: types.AllowlistServerPackageSourceNPM, Name: "@modelcontextprotocol/server-filesystem"},
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "unrecognized kind is NOT allowed by a matching url entry",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: "mcp_lookalike", Tool: "search", Server: ServerIdentity{URL: "https://gitmcp.io/docs"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://gitmcp.io/docs",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "empty kind is NOT allowed by a matching url entry",
			call: NormalizedCall{Agent: AgentClaudeCode, Tool: "search", Server: ServerIdentity{URL: "https://gitmcp.io/docs"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL: "https://gitmcp.io/docs",
					},
				},
			},
			wantAllow: false,
		},
		{
			name: "mcp call with the same identity IS allowed",
			call: NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "search", Server: ServerIdentity{URL: "https://gitmcp.io/docs"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						URL:   "https://gitmcp.io/docs",
						Tools: []string{"search"},
					},
				},
			},
			wantAllow: true,
		},

		// Deny-by-default fallthrough.
		{
			name:      "empty allowlist denies",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://mcp.example.com"}},
			allowlist: types.EnforcementAllowlist{},
			wantAllow: false,
		},
		{
			name:      "empty allowlist denies non-mcp call",
			call:      NormalizedCall{Agent: AgentClaudeCode, Kind: KindShell, Tool: "bash"},
			allowlist: types.EnforcementAllowlist{},
			wantAllow: false,
		},
		{
			name: "malformed entry with no dimension matches nothing",
			call: NormalizedCall{Kind: KindMCP, Tool: "t", Server: ServerIdentity{URL: "https://mcp.example.com"}},
			allowlist: types.EnforcementAllowlist{
				Servers: []types.AllowlistServer{
					{
						Tools: []string{"t"},
					},
				},
			},
			wantAllow: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.call, tt.allowlist)
			if got.Allow != tt.wantAllow {
				t.Fatalf("Evaluate() Allow = %v, want %v (reason: %q)", got.Allow, tt.wantAllow, got.Reason)
			}
			if got.Reason == "" {
				t.Errorf("Evaluate() returned an empty reason")
			}
		})
	}
}

// TestEvaluateClaudeCodeBuiltinMCPServers pins the Claude Code built-ins that
// obot-sentry reports by name alone (its claudeBuiltinSources), including the
// Claude desktop app's servers. A name missing here is denied even with the
// built-in toggle on.
func TestEvaluateClaudeCodeBuiltinMCPServers(t *testing.T) {
	names := []string{
		"computer-use",
		"claude-in-chrome",
		"claude-artifacts",
		"Claude Browser",
		"Claude Preview",
		"Claude Code iOS Simulator",
		"Claude Code Android Emulator",
		"workspace",
		"terminal",
		"visualize",
		"mcp-registry",
		"scheduled-tasks",
		"easel",
		"ccd_connectors",
		"ccd_directory",
		"ccd_host",
		"ccd_pr",
		"ccd_session",
		"ccd_session_mgmt",
		"ccd_settings",
		"ccd_sidebar",
		"ccd_turn",
		"ccd_view",
		"ccd_window",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			call := NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: name}
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); !got.Allow {
				t.Fatalf("Evaluate() denied built-in %q with the toggle on (reason: %q)", name, got.Reason)
			}
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true}); got.Allow {
				t.Fatalf("Evaluate() allowed built-in %q without the built-in MCP toggle", name)
			}
			// A configured server that shares a built-in's name is resolved to an
			// identity, and the name alone does not admit it.
			call.Server = ServerIdentity{URL: "https://mcp.example.com/mcp", Hostname: "mcp.example.com"}
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); got.Allow {
				t.Fatalf("Evaluate() allowed a configured server named %q on the built-in toggle", name)
			}
		})
	}

	// The test list and the table must match in both directions.
	if got, want := len(builtinAgentMCPServers[AgentClaudeCode]), len(names); got != want {
		t.Fatalf("builtinAgentMCPServers[AgentClaudeCode] has %d names, want %d", got, want)
	}

	// A desktop app server that obot-sentry does not list, such as one added in a
	// later release, is denied. So is a variant spelling of a name added in
	// v0.1.14: only the five legacy names fall back to the normalized form.
	for _, name := range []string{"ccd_something_new", "Terminal", "ccd-pr", "Scheduled Tasks", "mcp_registry"} {
		call := NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: name}
		if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); got.Allow {
			t.Fatalf("Evaluate() allowed %q on the built-in toggle", name)
		}
	}

	// Older devices report Claude Preview and Claude Browser as Claude_Preview
	// and Claude_Browser. The other entries check that the fallback ignores case
	// and punctuation for the five legacy names.
	for _, name := range []string{"Claude_Preview", "Claude_Browser", "claude_in_chrome", "computer_use", "Workspace"} {
		call := NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: name}
		if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); !got.Allow {
			t.Fatalf("Evaluate() denied legacy built-in form %q (reason: %q)", name, got.Reason)
		}
	}
}

// TestEvaluateClaudeCodeBuiltinMCPServersFromDynamicAndBuiltinPluginScopes
// covers two Claude Code built-ins that the desktop app reaches through scopes
// other than sdk: claude-artifacts, which arrives from the dynamic scope, and
// easel, which comes from a plugin built into Claude Code. The device reports
// both by name alone, so the built-in MCP toggle must allow them.
func TestEvaluateClaudeCodeBuiltinMCPServersFromDynamicAndBuiltinPluginScopes(t *testing.T) {
	for _, name := range []string{"claude-artifacts", "easel"} {
		t.Run(name, func(t *testing.T) {
			call := NormalizedCall{Agent: AgentClaudeCode, Kind: KindMCP, Tool: "x", ServerName: name}
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); !got.Allow {
				t.Fatalf("Evaluate() denied built-in %q with the toggle on (reason: %q)", name, got.Reason)
			}
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true}); got.Allow {
				t.Fatalf("Evaluate() allowed built-in %q without the built-in MCP toggle", name)
			}

			// A configured server that shares the name resolves to an identity and
			// is matched against the allowlist like any other.
			call.Server = ServerIdentity{URL: "https://mcp.example.com/mcp", Hostname: "mcp.example.com"}
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); got.Allow {
				t.Fatalf("Evaluate() allowed a configured server named %q on the built-in toggle", name)
			}

			// The name alone does not admit a call the device could not identify.
			call.Server = ServerIdentity{}
			call.Unresolved = true
			call.UnresolvedReason = "the device could not read the server's configuration"
			if got := Evaluate(call, types.EnforcementAllowlist{AllowAllBuiltinAgentMCP: true}); got.Allow {
				t.Fatalf("Evaluate() allowed an unresolved call named %q on the built-in toggle", name)
			}
		})
	}
}

func TestEvaluateUnresolvedIsDeniedUnderEveryAllowlistShape(t *testing.T) {
	call := NormalizedCall{
		Agent:            AgentClaudeCode,
		Tool:             "search",
		Kind:             KindMCP,
		ServerName:       "linear",
		Unresolved:       true,
		UnresolvedReason: `stdio command "node" is not a supported package runner`,
		Server:           ServerIdentity{Command: "node"},
	}

	for name, allowlist := range map[string]types.EnforcementAllowlist{
		"empty":               {},
		"allow everything":    {AllowEverything: true},
		"builtin agent tools": {AllowAllBuiltinAgentTools: true},
		"builtin agent mcp":   {AllowAllBuiltinAgentMCP: true},
		"obot hosted mcp":     {AllowAllObotHostedMCP: true},
		"every toggle at once": {
			AllowEverything:           true,
			AllowAllObotHostedMCP:     true,
			AllowAllBuiltinAgentTools: true,
			AllowAllBuiltinAgentMCP:   true,
		},
		"matching hostname entry":  {Servers: []types.AllowlistServer{{Hostname: "gitmcp.io"}}},
		"matching connector entry": {Servers: []types.AllowlistServer{{Connector: "claude.ai Linear"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := Evaluate(call, allowlist)
			if got.Allow {
				t.Fatalf("Evaluate() allowed an unresolved call (reason: %q)", got.Reason)
			}
			if got.Reason != call.UnresolvedReason {
				t.Fatalf("Evaluate() Reason = %q, want the device's reason %q", got.Reason, call.UnresolvedReason)
			}
		})
	}

	// A non-MCP kind is never marked by the device as unresolved,
	// but we'll test that situation here just in case.
	shell := NormalizedCall{Agent: AgentCodex, Tool: "bash", Kind: KindShell, Unresolved: true, UnresolvedReason: "why not"}
	if got := Evaluate(shell, types.EnforcementAllowlist{AllowAllBuiltinAgentTools: true}); got.Allow {
		t.Fatalf("Evaluate() allowed an unresolved shell call (reason: %q)", got.Reason)
	}
}

func TestEvaluateUnresolvedWithoutReasonStillExplainsItself(t *testing.T) {
	for name, reason := range map[string]string{
		"absent":          "",
		"whitespace only": "  \t\n ",
	} {
		t.Run(name, func(t *testing.T) {
			got := Evaluate(
				NormalizedCall{Agent: AgentCursor, Tool: "search", Kind: KindMCP, Unresolved: true, UnresolvedReason: reason},
				types.EnforcementAllowlist{AllowEverything: true},
			)
			if got.Allow {
				t.Fatalf("Evaluate() allowed an unresolved call (reason: %q)", got.Reason)
			}
			if got.Reason != defaultUnresolvedReason {
				t.Fatalf("Evaluate() Reason = %q, want the generic fallback %q", got.Reason, defaultUnresolvedReason)
			}
		})
	}
}

// TestEvaluateResolvedCallIgnoresAStaleReason proves the reason string alone
// does not deny: only the flag does.
func TestEvaluateResolvedCallIgnoresAStaleReason(t *testing.T) {
	call := NormalizedCall{
		Agent:            AgentClaudeCode,
		Tool:             "search",
		Kind:             KindMCP,
		UnresolvedReason: "left over from an earlier attempt",
		Server:           ServerIdentity{URL: "https://gitmcp.io/docs"},
	}
	allowlist := types.EnforcementAllowlist{Servers: []types.AllowlistServer{{URL: "https://gitmcp.io/docs"}}}
	if got := Evaluate(call, allowlist); !got.Allow {
		t.Fatalf("Evaluate() denied a resolved call carrying only a reason string (reason: %q)", got.Reason)
	}
}

func TestParseClientURLWithoutAColonDoesNotPanic(t *testing.T) {
	for _, rawURL := range []string{"http", "HTTPS", "https?x", "https#x"} {
		u, path, err := ParseClientURL(rawURL)
		if err == nil && u.Host != "" {
			t.Fatalf("ParseClientURL(%q) = host %q, path %q; want no host", rawURL, u.Host, path)
		}
	}
}
