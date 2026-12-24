// Package names holds the product's file and command names. It is the only
// place they live; cutover changes them to the proof of concept's names.
package names

const (
	Binary     = "ralph"
	ProjectDir = ".ralph"
	GlobalDir  = "ralph"
	// StoreIDFile is in ProjectDir, named so the database's ignore rule covers it.
	StoreIDFile = "ralph.db.store_id"
	// ApprovalsFile is in GlobalDir under the user config directory.
	ApprovalsFile = "approvals.json"
	// CloneIDFile and UnreportedFile are in ProjectDir and belong to one clone,
	// so git ignores them.
	CloneIDFile    = "clone_id"
	UnreportedFile = "unreported.json"
	// LoopSessionEnv marks a loop's harness session and everything it starts.
	// It has no double underscore, so it cannot override a nested setting.
	LoopSessionEnv = "RALPH_LOOP_SESSION"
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
