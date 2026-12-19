package sqlite

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const chunkColumns = `c.id, c.owner_kind, c.owner_id, c.initiative_id, c.seq, c.text, c.content_hash, c.model, c.dims, c.embedding`

// chunkOwners lists every chunk owner with its project and whether it counts as
// archived: an archived initiative, anything under one, or an archived document.
const chunkOwners = `(
	SELECT 'initiative' AS kind, i.id AS id, i.project_id AS project_id, i.archived_at IS NOT NULL AS archived
	FROM initiatives i
	UNION ALL
	SELECT 'milestone', m.id, i.project_id, i.archived_at IS NOT NULL
	FROM milestones m JOIN initiatives i ON i.id = m.initiative_id
	UNION ALL
	SELECT 'task', t.id, i.project_id, i.archived_at IS NOT NULL
	FROM tasks t JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id
	UNION ALL
	SELECT 'document', d.id, d.project_id,
		d.archived_at IS NOT NULL OR COALESCE(i.archived_at IS NOT NULL, 0)
	FROM documents d LEFT JOIN initiatives i ON i.id = d.initiative_id
) o ON o.kind = c.owner_kind AND o.id = c.owner_id`

func scanChunk(row scanner) (store.Chunk, error) {
	var c store.Chunk
	var kind string
	var initiative sql.NullInt64
	var dims int
	var blob []byte
	if err := row.Scan(&c.ID, &kind, &c.Owner.ID, &initiative, &c.Seq, &c.Text, &c.ContentHash, &c.Model, &dims, &blob); err != nil {
		return store.Chunk{}, err
	}
	c.Owner.Kind = domain.Kind(kind)
	c.InitiativeID = initiative.Int64
	if blob != nil {
		vec, err := decodeVector(blob, dims)
		if err != nil {
			return store.Chunk{}, fmt.Errorf("chunk %d: %w", c.ID, err)
		}
		c.Embedding = vec
	}
	return c, nil
}

func encodeVector(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

func decodeVector(b []byte, dims int) ([]float32, error) {
	if len(b) != 4*dims {
		return nil, fmt.Errorf("embedding blob of %d bytes does not match %d dimensions", len(b), dims)
	}
	v := make([]float32, dims)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v, nil
}

func collectRows[T any](rows *sql.Rows, what string, scan func(scanner) (T, error)) ([]T, error) {
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

func validChunkOwner(owner store.Owner, what string) error {
	for _, k := range domain.Kinds() {
		if owner.Kind == k {
			return nil
		}
	}
	return fmt.Errorf("%s: owner kind %q cannot own chunks: %w", what, owner.Kind, domain.ErrInvalid)
}

// ownerInitiative returns the initiative the owner belongs to, or 0 for a
// project-wide document, and ErrNotFound when the owner does not exist.
func (s *Store) ownerInitiative(ctx context.Context, owner store.Owner, what string) (int64, error) {
	var query string
	switch owner.Kind {
	case domain.KindInitiative:
		query = `SELECT id FROM initiatives WHERE id = ?`
	case domain.KindMilestone:
		query = `SELECT initiative_id FROM milestones WHERE id = ?`
	case domain.KindTask:
		query = `SELECT m.initiative_id FROM tasks t JOIN milestones m ON m.id = t.milestone_id WHERE t.id = ?`
	default:
		query = `SELECT initiative_id FROM documents WHERE id = ?`
	}
	var initiative sql.NullInt64
	if err := s.q.QueryRowContext(ctx, query, owner.ID).Scan(&initiative); err != nil {
		return 0, mapError(err, fmt.Sprintf("%s: %s %d", what, owner.Kind, owner.ID), false)
	}
	return initiative.Int64, nil
}

// ReplaceChunks stores the chunks as the owner's complete set.
func (s *Store) ReplaceChunks(ctx context.Context, owner store.Owner, chunks []store.Chunk) error {
	what := fmt.Sprintf("replacing chunks of %s %d", owner.Kind, owner.ID)
	if err := validChunkOwner(owner, what); err != nil {
		return err
	}
	stored := make([]store.Chunk, len(chunks))
	err := s.inTx(ctx, func(tx *Store) error {
		initiative, err := tx.ownerInitiative(ctx, owner, what)
		if err != nil {
			return err
		}
		rows, err := tx.q.QueryContext(ctx,
			`SELECT `+chunkColumns+` FROM chunks c
			 WHERE c.owner_kind = ? AND c.owner_id = ? AND c.embedding IS NOT NULL ORDER BY c.seq`,
			string(owner.Kind), owner.ID)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		previous, err := collectRows(rows, what, scanChunk)
		if err != nil {
			return err
		}
		reuse := make(map[string]store.Chunk, len(previous))
		for _, c := range previous {
			reuse[c.ContentHash] = c
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM chunks WHERE owner_kind = ? AND owner_id = ?`,
			string(owner.Kind), owner.ID); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		for i, c := range chunks {
			c.Owner, c.InitiativeID, c.Seq = owner, initiative, i
			if len(c.Embedding) == 0 {
				c.Model, c.Embedding = "", nil
				if prev, ok := reuse[c.ContentHash]; ok {
					c.Model, c.Embedding = prev.Model, prev.Embedding
				}
			}
			var blob []byte
			if len(c.Embedding) > 0 {
				blob = encodeVector(c.Embedding)
			}
			res, err := tx.q.ExecContext(ctx,
				`INSERT INTO chunks (owner_kind, owner_id, initiative_id, seq, text, content_hash, model, dims, embedding)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				string(owner.Kind), owner.ID, sql.NullInt64{Int64: initiative, Valid: initiative != 0}, c.Seq, c.Text, c.ContentHash,
				c.Model, len(c.Embedding), blob)
			if err != nil {
				return mapError(err, what, false)
			}
			if c.ID, err = res.LastInsertId(); err != nil {
				return fmt.Errorf("%s: %w", what, err)
			}
			stored[i] = c
		}
		return nil
	})
	if err != nil {
		return err
	}
	copy(chunks, stored)
	return nil
}

// OwnerChunks returns the owner's chunks in ascending Seq order.
func (s *Store) OwnerChunks(ctx context.Context, owner store.Owner) ([]store.Chunk, error) {
	what := fmt.Sprintf("listing chunks of %s %d", owner.Kind, owner.ID)
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+chunkColumns+` FROM chunks c WHERE c.owner_kind = ? AND c.owner_id = ? ORDER BY c.seq`,
		string(owner.Kind), owner.ID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return collectRows(rows, what, scanChunk)
}

// SetEmbedding stores the model and vector of a chunk.
func (s *Store) SetEmbedding(ctx context.Context, chunkID int64, model string, vec []float32) error {
	what := fmt.Sprintf("setting embedding of chunk %d", chunkID)
	if len(vec) == 0 {
		return fmt.Errorf("%s: vector is empty: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx, `UPDATE chunks SET model = ?, dims = ?, embedding = ? WHERE id = ?`,
		model, len(vec), encodeVector(vec), chunkID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

func requireChunkProject(projectID int64, what string) error {
	if projectID == 0 {
		return fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	return nil
}

// chunkConditions returns the WHERE conditions and arguments of a filter,
// assuming the chunks table is aliased c and joined with chunkOwners as o.
func chunkConditions(f store.ChunkFilter) ([]string, []any) {
	conds := []string{`o.project_id = ?`}
	args := []any{f.ProjectID}
	if len(f.Kinds) > 0 {
		conds = append(conds, `c.owner_kind IN (?`+strings.Repeat(`, ?`, len(f.Kinds)-1)+`)`)
		for _, k := range f.Kinds {
			args = append(args, string(k))
		}
	}
	if f.InitiativeID != 0 {
		conds = append(conds, `c.initiative_id = ?`)
		args = append(args, f.InitiativeID)
	}
	if f.ExcludeArchived {
		conds = append(conds, `o.archived = 0`)
	}
	return conds, args
}

// StaleChunks returns the project's chunks that need an embedding by the model.
func (s *Store) StaleChunks(ctx context.Context, projectID int64, model string, limit int) ([]store.Chunk, error) {
	const what = "listing stale chunks"
	if err := requireChunkProject(projectID, what); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+chunkColumns+` FROM chunks c JOIN `+chunkOwners+`
		 WHERE o.project_id = ? AND (c.embedding IS NULL OR c.model <> ?)
		 ORDER BY c.id LIMIT ?`, projectID, model, limit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return collectRows(rows, what, scanChunk)
}

// CountStaleChunks counts the project's chunks that need an embedding by the model.
func (s *Store) CountStaleChunks(ctx context.Context, projectID int64, model string) (int, error) {
	const what = "counting stale chunks"
	if err := requireChunkProject(projectID, what); err != nil {
		return 0, err
	}
	var n int
	err := s.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM chunks c JOIN `+chunkOwners+`
		 WHERE o.project_id = ? AND (c.embedding IS NULL OR c.model <> ?)`, projectID, model).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return n, nil
}

// EmbeddedChunks returns the filtered chunks embedded by the model.
func (s *Store) EmbeddedChunks(ctx context.Context, model string, f store.ChunkFilter) ([]store.Chunk, error) {
	const what = "listing embedded chunks"
	if err := requireChunkProject(f.ProjectID, what); err != nil {
		return nil, err
	}
	conds, args := chunkConditions(f)
	conds = append(conds, `c.embedding IS NOT NULL`, `c.model = ?`)
	args = append(args, model)
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+chunkColumns+` FROM chunks c JOIN `+chunkOwners+`
		 WHERE `+strings.Join(conds, ` AND `)+` ORDER BY c.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return collectRows(rows, what, scanChunk)
}

// matchQuery turns free text into an FTS5 query matching any of its words, each
// quoted so the text cannot inject FTS5 syntax. It is empty without words.
func matchQuery(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		words[i] = `"` + w + `"`
	}
	return strings.Join(words, " OR ")
}

// KeywordSearch returns the filtered chunks matching any word of the query,
// best first.
func (s *Store) KeywordSearch(ctx context.Context, query string, f store.ChunkFilter, limit int) ([]store.KeywordHit, error) {
	const what = "searching chunks by keyword"
	if err := requireChunkProject(f.ProjectID, what); err != nil {
		return nil, err
	}
	match := matchQuery(query)
	if match == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = -1
	}
	conds, args := chunkConditions(f)
	args = append([]any{match}, args...)
	args = append(args, limit)
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+chunkColumns+`, bm25(chunks_fts) AS rank
		 FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid JOIN `+chunkOwners+`
		 WHERE chunks_fts MATCH ? AND `+strings.Join(conds, ` AND `)+`
		 ORDER BY rank, c.id LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return collectRows(rows, what, func(row scanner) (store.KeywordHit, error) {
		var h store.KeywordHit
		var kind string
		var initiative sql.NullInt64
		var dims int
		var blob []byte
		var rank float64
		c := &h.Chunk
		if err := row.Scan(&c.ID, &kind, &c.Owner.ID, &initiative, &c.Seq, &c.Text, &c.ContentHash, &c.Model, &dims, &blob, &rank); err != nil {
			return h, err
		}
		c.Owner.Kind = domain.Kind(kind)
		c.InitiativeID = initiative.Int64
		h.Score = -rank
		return h, nil
	})
}
