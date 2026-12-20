package migrate

// Report is what a migration, a dry run or a verification says about a source
// and its target.
type Report struct {
	Source        string       `json:"source"`
	SchemaVersion int          `json:"schema_version"`
	TargetProject string       `json:"target_project"`
	DryRun        bool         `json:"dry_run"`
	Tables        []TableCount `json:"tables"`
	Warnings      []Warning    `json:"warnings"`
	Differences   []Difference `json:"differences"`
	OK            bool         `json:"ok"`
}

// TableCount is a table's row count in the source and in the target.
type TableCount struct {
	Name   string `json:"name"`
	Source int    `json:"source"`
	Target int    `json:"target"`
}

// Difference is a field that differs between the source and the target.
type Difference struct {
	Table  string `json:"table"`
	ID     int64  `json:"id"`
	Field  string `json:"field"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// NewReport builds the report of a source mapped onto the project named
// target, whose tables hold the mapped rows (or would, for a dry run). It has
// no differences.
func NewReport(src *Source, m Mapping, target string, dryRun bool) Report {
	s := m.Snapshot
	counts := []TableCount{
		{Name: "initiatives", Source: len(src.Initiatives), Target: len(s.Initiatives)},
		{Name: "milestones", Source: len(src.Milestones), Target: len(s.Milestones)},
		{Name: "milestone_dependencies", Source: len(src.Dependencies), Target: len(s.Dependencies)},
		{Name: "tasks", Source: len(src.Tasks), Target: len(s.Tasks)},
		{Name: "task_notes", Source: len(src.Notes), Target: len(s.Notes)},
		{Name: "documents", Source: len(src.Documents), Target: len(s.Documents)},
		{Name: "imports", Source: len(src.Imports), Target: len(s.Imports)},
		{Name: "import_documents", Source: len(src.ImportLinks), Target: len(s.ImportLinks)},
		{Name: "store_meta", Source: len(src.Meta), Target: len(s.Meta)},
	}
	warnings := m.Warnings
	if warnings == nil {
		warnings = []Warning{}
	}
	return Report{
		Source: src.Path, SchemaVersion: src.SchemaVersion, TargetProject: target, DryRun: dryRun,
		Tables: counts, Warnings: warnings, Differences: []Difference{}, OK: true,
	}
}
