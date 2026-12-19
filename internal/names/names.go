// Package names holds the product's file and command names. It is the only
// place they live; cutover changes them to the proof of concept's names.
package names

const (
	Binary     = "ralph-next"
	ProjectDir = ".ralph-next"
	GlobalDir  = "ralph-next"
)

const (
	MCPServerName    = Binary
	CommandNamespace = Binary

	ClaudeMDBegin = "<!-- " + CommandNamespace + ":begin -->"
	ClaudeMDEnd   = "<!-- " + CommandNamespace + ":end -->"
)

// ToolName returns the name Claude Code gives one of the MCP server's tools.
func ToolName(tool string) string {
	return "mcp__" + MCPServerName + "__" + tool
}
