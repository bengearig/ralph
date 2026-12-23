package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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

// matchTerms turns free text into one FTS5 query per distinct word, ignoring
// case, each quoted so the text cannot inject FTS5 syntax.
func matchTerms(text string) []string {
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	seen := make(map[string]bool, len(words))
	var terms []string
	for _, w := range words {
		// Upper first, so that letters with several lower forms fold together.
		key := strings.ToLower(strings.ToUpper(w))
		if !seen[key] {
			seen[key] = true
			terms = append(terms, `"`+w+`"`)
		}
	}
	return terms
}

const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// KeywordSearch returns the filtered chunks matching any word of the query,
// best first. It scores with its own BM25: FTS5's bm25() takes its statistics
// from the table, which every project shares.
func (s *Store) KeywordSearch(ctx context.Context, query string, f store.ChunkFilter, limit int) ([]store.KeywordHit, error) {
	const what = "searching chunks by keyword"
	if err := requireChunkProject(f.ProjectID, what); err != nil {
		return nil, err
	}
	terms := matchTerms(query)
	if len(terms) == 0 {
		return nil, nil
	}
	var hits []store.KeywordHit
	err := s.inReadTx(ctx, func(tx *Store) error {
		corpus, err := tx.keywordCorpus(ctx, f, what)
		if err != nil {
			return err
		}
		scores := map[int64]float64{}
		for _, term := range terms {
			matches, err := tx.termMatches(ctx, f.ProjectID, term, what)
			if err != nil {
				return err
			}
			df := float64(len(matches))
			idf := math.Log(1 + (float64(len(corpus.chunks))-df+0.5)/(df+0.5))
			for _, m := range matches {
				c := corpus.chunks[m.id]
				if !c.wanted {
					continue
				}
				tf := float64(m.tf)
				norm := 1 - bm25B + bm25B*float64(c.length)/corpus.meanLength
				scores[m.id] += idf * tf * (bm25K1 + 1) / (tf + bm25K1*norm)
			}
		}
		hits, err = tx.rankedHits(ctx, scores, limit, what)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

type corpusChunk struct {
	length int
	// wanted reports whether the chunk passes the whole filter.
	wanted bool
}

type keywordCorpus struct {
	chunks     map[int64]corpusChunk
	meanLength float64
}

// keywordCorpus reads every chunk of the filter's project, whatever else the
// filter says, so that narrowing it changes no score.
func (s *Store) keywordCorpus(ctx context.Context, f store.ChunkFilter, what string) (keywordCorpus, error) {
	conds, args := chunkConditions(f)
	args = append(args, f.ProjectID)
	// A project-wide document has no initiative, so a condition can be NULL.
	rows, err := s.q.QueryContext(ctx,
		`SELECT c.id, c.text, COALESCE(`+strings.Join(conds, ` AND `)+`, 0)
		 FROM chunks c JOIN `+chunkOwners+`
		 WHERE o.project_id = ?`, args...)
	if err != nil {
		return keywordCorpus{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	corpus := keywordCorpus{chunks: map[int64]corpusChunk{}}
	total := 0
	for rows.Next() {
		var id int64
		var text sql.RawBytes
		var c corpusChunk
		if err := rows.Scan(&id, &text, &c.wanted); err != nil {
			return keywordCorpus{}, fmt.Errorf("%s: %w", what, err)
		}
		// Counted here because SQLite's length() stops at a NUL.
		c.length = utf8.RuneCount(text)
		total += c.length
		corpus.chunks[id] = c
	}
	if err := rows.Err(); err != nil {
		return keywordCorpus{}, fmt.Errorf("%s: %w", what, err)
	}
	if len(corpus.chunks) > 0 {
		corpus.meanLength = float64(total) / float64(len(corpus.chunks))
	}
	return corpus, nil
}

type termMatch struct {
	id int64
	tf int
}

// termMatches returns the project's chunks matching the term. tf is the bytes a
// one-byte highlight() marker adds per match. The baseline is highlight() without
// it, not the text, because highlight() drops text at a NUL.
func (s *Store) termMatches(ctx context.Context, projectID int64, term, what string) ([]termMatch, error) {
	rows, err := s.q.QueryContext(ctx,
		`SELECT c.id, length(CAST(highlight(chunks_fts, 0, char(1), '') AS BLOB))
		   - length(CAST(highlight(chunks_fts, 0, '', '') AS BLOB))
		 FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid JOIN `+chunkOwners+`
		 WHERE chunks_fts MATCH ? AND o.project_id = ?`, term, projectID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return collectRows(rows, what, func(row scanner) (termMatch, error) {
		var m termMatch
		err := row.Scan(&m.id, &m.tf)
		return m, err
	})
}

// rankedHits loads the best scored chunks, without their embeddings.
func (s *Store) rankedHits(ctx context.Context, scores map[int64]float64, limit int, what string) ([]store.KeywordHit, error) {
	if len(scores) == 0 {
		return nil, nil
	}
	ids := slices.SortedFunc(maps.Keys(scores), func(a, b int64) int {
		return cmp.Or(cmp.Compare(scores[b], scores[a]), cmp.Compare(a, b))
	})
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	rows, err := s.q.QueryContext(ctx,
		`SELECT id, owner_kind, owner_id, initiative_id, seq, text, content_hash, model
		 FROM chunks WHERE id IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	chunks, err := collectRows(rows, what, func(row scanner) (store.Chunk, error) {
		var c store.Chunk
		var kind string
		var initiative sql.NullInt64
		err := row.Scan(&c.ID, &kind, &c.Owner.ID, &initiative, &c.Seq, &c.Text, &c.ContentHash, &c.Model)
		c.Owner.Kind = domain.Kind(kind)
		c.InitiativeID = initiative.Int64
		return c, err
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]store.Chunk, len(chunks))
	for _, c := range chunks {
		byID[c.ID] = c
	}
	hits := make([]store.KeywordHit, len(ids))
	for i, id := range ids {
		hits[i] = store.KeywordHit{Chunk: byID[id], Score: scores[id]}
	}
	return hits, nil
}
