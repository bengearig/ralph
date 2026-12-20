// Package migrate reads the proof of concept's plan database so that it can be
// copied into the new store.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// SupportedSchemaVersion is the last schema version of the proof of concept.
const SupportedSchemaVersion = 13

// Source holds every migrated row of a proof of concept database exactly as
// stored: times are the stored text, and a nullable foreign key is a pointer.
type Source struct {
	Path          string
	SchemaVersion int

	Initiatives  []Initiative
	Milestones   []Milestone
	Dependencies []Dependency
	Tasks        []Task
	Notes        []Note
	Documents    []Document
	Imports      []Import
	ImportLinks  []ImportLink
	Meta         []MetaEntry

	// Sequences maps a table to its sqlite_sequence value; a table without a
	// row has 0.
	Sequences map[string]int64
	// CardCount is the number of rows in the cards table; they are not read.
	CardCount int
}

// Initiative is a row of initiatives. ParentCard and Sprint are read only so
// that card data can be refused.
type Initiative struct {
	ID         int64
	Slug       string
	Title      string
	Brief      string
	ArchivedAt string
	ParentCard string
	Sprint     string
	CreatedAt  string
	UpdatedAt  string
}

// Milestone is a row of milestones.
type Milestone struct {
	ID           int64
	InitiativeID int64
	Slug         string
	Title        string
	Description  string
	Position     int64
	Branch       string
	BaseCommit   string
	HeadCommit   string
	PRProvider   string
	PRNamespace  string
	PRRepository string
	PRNumber     int64
	CreatedAt    string
	UpdatedAt    string
}

// Dependency is a row of milestone_dependencies.
type Dependency struct {
	MilestoneID int64
	DependsOnID int64
	CreatedAt   string
}

// Task is a row of tasks.
type Task struct {
	ID                 int64
	MilestoneID        int64
	Title              string
	Description        string
	AcceptanceCriteria string
	Status             string
	Position           int64
	FailureCount       int64
	BlockedReason      string
	CommitHash         string
	CreatedAt          string
	UpdatedAt          string
}

// Note is a row of task_notes.
type Note struct {
	ID        int64
	TaskID    int64
	Kind      string
	Body      string
	CreatedAt string
}

// Document is a row of documents; a nil InitiativeID is project scope.
type Document struct {
	ID                 int64
	InitiativeID       *int64
	OriginInitiativeID *int64
	Kind               string
	Slug               string
	Title              string
	Body               string
	ArchivedAt         string
	CreatedAt          string
	UpdatedAt          string
}

// Import is a row of imports.
type Import struct {
	ID           int64
	Path         string
	Status       string
	Content      string
	ContentHash  string
	Size         int64
	LastDoneHash string
	Note         string
	QueuedAt     string
	ProcessedAt  string
}

// ImportLink is a row of import_documents.
type ImportLink struct {
	ImportID   int64
	DocumentID int64
	Relation   string
	CreatedAt  string
}

// MetaEntry is a row of store_meta.
type MetaEntry struct {
	Key   string
	Value string
}

var sequenceTables = []string{"initiatives", "milestones", "tasks", "task_notes", "documents", "imports"}

// readHooks maps a database path to a function called with the table name
// after each table is read, so a test can interleave a write.
var readHooks sync.Map

// Read reads the proof of concept database at path in one read-only
// transaction. It never creates or changes the file.
func Read(ctx context.Context, path string) (_ *Source, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolving source database path: %w", err)
	}
	info, err := os.Stat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("source database %s does not exist", abs)
	case err != nil:
		return nil, fmt.Errorf("checking source database: %w", err)
	case info.IsDir():
		return nil, fmt.Errorf("source database %s is a directory, not a file", abs)
	}

	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("opening source database: %w", err)
	}
	defer func() {
		if cerr := db.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("closing source database: %w", cerr))
		}
	}()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("beginning read transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	version, err := checkSchema(ctx, tx)
	if err != nil {
		return nil, err
	}
	src := &Source{Path: abs, SchemaVersion: version}
	hook, _ := readHooks.Load(abs)

	steps := []struct {
		table string
		read  func() error
	}{
		{"initiatives", func() (err error) { src.Initiatives, err = readInitiatives(ctx, tx); return }},
		{"milestones", func() (err error) { src.Milestones, err = readMilestones(ctx, tx); return }},
		{"milestone_dependencies", func() (err error) { src.Dependencies, err = readDependencies(ctx, tx); return }},
		{"tasks", func() (err error) { src.Tasks, err = readTasks(ctx, tx); return }},
		{"task_notes", func() (err error) { src.Notes, err = readNotes(ctx, tx); return }},
		{"documents", func() (err error) { src.Documents, err = readDocuments(ctx, tx); return }},
		{"imports", func() (err error) { src.Imports, err = readImports(ctx, tx); return }},
		{"import_documents", func() (err error) { src.ImportLinks, err = readImportLinks(ctx, tx); return }},
		{"store_meta", func() (err error) { src.Meta, err = readMeta(ctx, tx); return }},
		{"sqlite_sequence", func() (err error) { src.Sequences, err = readSequences(ctx, tx); return }},
		{"cards", func() error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cards`).Scan(&src.CardCount)
		}},
	}
	for _, step := range steps {
		if err := step.read(); err != nil {
			return nil, fmt.Errorf("reading %s: %w", step.table, err)
		}
		if hook != nil {
			hook.(func(table string))(step.table)
		}
	}
	return src, nil
}

func checkSchema(ctx context.Context, tx *sql.Tx) (int, error) {
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&n); err != nil {
		return 0, fmt.Errorf("not a ralph database: %w", err)
	}
	if n == 0 {
		return 0, errors.New("not a ralph database")
	}
	rows, err := tx.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return 0, fmt.Errorf("reading schema_migrations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	have := map[int]bool{}
	highest := 0
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return 0, fmt.Errorf("reading schema_migrations: %w", err)
		}
		have[v] = true
		highest = max(highest, v)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("reading schema_migrations: %w", err)
	}
	switch {
	case highest > SupportedSchemaVersion:
		return 0, fmt.Errorf("source database schema version %d is newer than this migration supports (%d)", highest, SupportedSchemaVersion)
	case highest < SupportedSchemaVersion:
		return 0, fmt.Errorf("source database is at schema version %d; open it once with the proof of concept so it upgrades, then run the migration again", highest)
	}
	for v := 1; v <= SupportedSchemaVersion; v++ {
		if !have[v] {
			return 0, fmt.Errorf("source database schema_migrations is missing version %d", v)
		}
	}
	return highest, nil
}

func queryAll[T any](ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows) (T, error)) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func readInitiatives(ctx context.Context, tx *sql.Tx) ([]Initiative, error) {
	return queryAll(ctx, tx, `SELECT id, slug, title, brief, archived_at, parent_card, sprint, created_at, updated_at
		FROM initiatives ORDER BY id`, func(r *sql.Rows) (v Initiative, err error) {
		err = r.Scan(&v.ID, &v.Slug, &v.Title, &v.Brief, &v.ArchivedAt, &v.ParentCard, &v.Sprint, &v.CreatedAt, &v.UpdatedAt)
		return
	})
}

func readMilestones(ctx context.Context, tx *sql.Tx) ([]Milestone, error) {
	return queryAll(ctx, tx, `SELECT id, initiative_id, slug, title, description, position, branch, base_commit, head_commit,
		pr_provider, pr_namespace, pr_repository, pr_number, created_at, updated_at
		FROM milestones ORDER BY id`, func(r *sql.Rows) (v Milestone, err error) {
		err = r.Scan(&v.ID, &v.InitiativeID, &v.Slug, &v.Title, &v.Description, &v.Position, &v.Branch, &v.BaseCommit, &v.HeadCommit,
			&v.PRProvider, &v.PRNamespace, &v.PRRepository, &v.PRNumber, &v.CreatedAt, &v.UpdatedAt)
		return
	})
}

func readDependencies(ctx context.Context, tx *sql.Tx) ([]Dependency, error) {
	return queryAll(ctx, tx, `SELECT milestone_id, depends_on_id, created_at
		FROM milestone_dependencies ORDER BY milestone_id, depends_on_id`, func(r *sql.Rows) (v Dependency, err error) {
		err = r.Scan(&v.MilestoneID, &v.DependsOnID, &v.CreatedAt)
		return
	})
}

func readTasks(ctx context.Context, tx *sql.Tx) ([]Task, error) {
	return queryAll(ctx, tx, `SELECT id, milestone_id, title, description, acceptance_criteria, status, position, failure_count,
		blocked_reason, commit_hash, created_at, updated_at
		FROM tasks ORDER BY id`, func(r *sql.Rows) (v Task, err error) {
		err = r.Scan(&v.ID, &v.MilestoneID, &v.Title, &v.Description, &v.AcceptanceCriteria, &v.Status, &v.Position, &v.FailureCount,
			&v.BlockedReason, &v.CommitHash, &v.CreatedAt, &v.UpdatedAt)
		return
	})
}

func readNotes(ctx context.Context, tx *sql.Tx) ([]Note, error) {
	return queryAll(ctx, tx, `SELECT id, task_id, kind, body, created_at FROM task_notes ORDER BY id`,
		func(r *sql.Rows) (v Note, err error) {
			err = r.Scan(&v.ID, &v.TaskID, &v.Kind, &v.Body, &v.CreatedAt)
			return
		})
}

func readDocuments(ctx context.Context, tx *sql.Tx) ([]Document, error) {
	return queryAll(ctx, tx, `SELECT id, initiative_id, origin_initiative_id, kind, slug, title, body, archived_at, created_at, updated_at
		FROM documents ORDER BY id`, func(r *sql.Rows) (v Document, err error) {
		var initiative, origin sql.NullInt64
		err = r.Scan(&v.ID, &initiative, &origin, &v.Kind, &v.Slug, &v.Title, &v.Body, &v.ArchivedAt, &v.CreatedAt, &v.UpdatedAt)
		v.InitiativeID, v.OriginInitiativeID = nullable(initiative), nullable(origin)
		return
	})
}

func nullable(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}

func readImports(ctx context.Context, tx *sql.Tx) ([]Import, error) {
	return queryAll(ctx, tx, `SELECT id, path, status, content, content_hash, size, last_done_hash, note, queued_at, processed_at
		FROM imports ORDER BY id`, func(r *sql.Rows) (v Import, err error) {
		err = r.Scan(&v.ID, &v.Path, &v.Status, &v.Content, &v.ContentHash, &v.Size, &v.LastDoneHash, &v.Note, &v.QueuedAt, &v.ProcessedAt)
		return
	})
}

func readImportLinks(ctx context.Context, tx *sql.Tx) ([]ImportLink, error) {
	return queryAll(ctx, tx, `SELECT import_id, document_id, relation, created_at
		FROM import_documents ORDER BY import_id, document_id, relation`, func(r *sql.Rows) (v ImportLink, err error) {
		err = r.Scan(&v.ImportID, &v.DocumentID, &v.Relation, &v.CreatedAt)
		return
	})
}

func readMeta(ctx context.Context, tx *sql.Tx) ([]MetaEntry, error) {
	return queryAll(ctx, tx, `SELECT key, value FROM store_meta ORDER BY key`, func(r *sql.Rows) (v MetaEntry, err error) {
		err = r.Scan(&v.Key, &v.Value)
		return
	})
}

func readSequences(ctx context.Context, tx *sql.Tx) (map[string]int64, error) {
	seqs := make(map[string]int64, len(sequenceTables))
	for _, name := range sequenceTables {
		seqs[name] = 0
	}
	rows, err := tx.QueryContext(ctx, `SELECT name, seq FROM sqlite_sequence`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		var seq int64
		if err := rows.Scan(&name, &seq); err != nil {
			return nil, err
		}
		if _, ok := seqs[name]; ok {
			seqs[name] = seq
		}
	}
	return seqs, rows.Err()
}
