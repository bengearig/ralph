package postgres

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/keyword"
)

const chunkColumns = `c.id, c.owner_kind, c.owner_id, c.initiative_id, c.seq, c.text, c.content_hash, c.model, c.embedding::real[]`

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
	SELECT 'document', d.id, d.project_id, d.archived_at IS NOT NULL OR i.archived_at IS NOT NULL
	FROM documents d LEFT JOIN initiatives i ON i.id = d.initiative_id
) o ON o.kind = c.owner_kind AND o.id = c.owner_id`

// termMatchQuery counts, for each chunk of project $2 holding the word $1, the
// positions of the word's lexeme. A word the parser splits matches as a phrase
// and counts as its rarest part. The to_tsvector expression is the indexed one.
const termMatchQuery = `SELECT c.id, min(cardinality(u.positions))
	FROM chunks c JOIN ` + chunkOwners + `
	CROSS JOIN LATERAL unnest(to_tsvector('ralph_english'::regconfig, c.words)) u
	WHERE to_tsvector('ralph_english'::regconfig, c.words) @@ phraseto_tsquery('ralph_english'::regconfig, $1)
		AND u.lexeme = ANY (tsvector_to_array(to_tsvector('ralph_english'::regconfig, $1)))
		AND o.project_id = $2
	GROUP BY c.id`

// The text search parser reads a leading "1e5" of "1e5x" as a number and splits
// the rest off.
var parserSplits = regexp.MustCompile(`^[0-9]+e[0-9]+[^0-9]`)

// searchWord is a word as it is indexed and looked up.
func searchWord(word string) string {
	w := keyword.Fold(word)
	if parserSplits.MatchString(w) {
		// A leading letter keeps the word whole. Folding turns every long s into
		// s, so no other word starts with one.
		return "ſ" + w
	}
	return w
}

// indexedWords is the text keyword search indexes for a chunk: its words alone,
// so that the parser finds no paths, versions or host names in it.
func indexedWords(text string) string {
	words := keyword.Words(text)
	for i, w := range words {
		words[i] = searchWord(w)
	}
	return strings.Join(words, " ")
}

func scanChunk(row pgx.Row) (store.Chunk, error) {
	var c store.Chunk
	var kind string
	var initiative *int64
	if err := row.Scan(&c.ID, &kind, &c.Owner.ID, &initiative, &c.Seq, &c.Text, &c.ContentHash, &c.Model, &c.Embedding); err != nil {
		return store.Chunk{}, err
	}
	c.Owner.Kind = domain.Kind(kind)
	if initiative != nil {
		c.InitiativeID = *initiative
	}
	return c, nil
}

// ownerInitiative returns the initiative the owner belongs to, or 0 for a
// project-wide document, and ErrNotFound when the owner does not exist.
func (s *Store) ownerInitiative(ctx context.Context, owner store.Owner, what string) (int64, error) {
	var query string
	switch owner.Kind {
	case domain.KindInitiative:
		query = `SELECT id FROM initiatives WHERE id = $1`
	case domain.KindMilestone:
		query = `SELECT initiative_id FROM milestones WHERE id = $1`
	case domain.KindTask:
		query = `SELECT m.initiative_id FROM tasks t JOIN milestones m ON m.id = t.milestone_id WHERE t.id = $1`
	default:
		query = `SELECT initiative_id FROM documents WHERE id = $1`
	}
	var initiative *int64
	if err := s.q.QueryRow(ctx, query, owner.ID).Scan(&initiative); err != nil {
		return 0, mapError(err, fmt.Sprintf("%s: %s %d", what, owner.Kind, owner.ID), false)
	}
	if initiative == nil {
		return 0, nil
	}
	return *initiative, nil
}

// ReplaceChunks stores the chunks as the owner's complete set.
func (s *Store) ReplaceChunks(ctx context.Context, owner store.Owner, chunks []store.Chunk) error {
	what := fmt.Sprintf("replacing chunks of %s %d", owner.Kind, owner.ID)
	if !slices.Contains(domain.Kinds(), owner.Kind) {
		return fmt.Errorf("%s: owner kind %q cannot own chunks: %w", what, owner.Kind, domain.ErrInvalid)
	}
	for i, c := range chunks {
		values := []string{c.Text, c.ContentHash}
		if len(c.Embedding) > 0 {
			values = append(values, c.Model)
		}
		if err := checkText(fmt.Sprintf("%s: chunk %d", what, i), values...); err != nil {
			return err
		}
	}
	stored := make([]store.Chunk, len(chunks))
	err := s.write(ctx, func(tx *Store) error {
		initiative, err := tx.ownerInitiative(ctx, owner, what)
		if err != nil {
			return err
		}
		previous, err := queryAll(ctx, tx.q, what, scanChunk,
			`SELECT `+chunkColumns+` FROM chunks c
			 WHERE c.owner_kind = $1 AND c.owner_id = $2 AND c.embedding IS NOT NULL ORDER BY c.seq`,
			string(owner.Kind), owner.ID)
		if err != nil {
			return err
		}
		reuse := make(map[string]store.Chunk, len(previous))
		for _, c := range previous {
			reuse[c.ContentHash] = c
		}
		if _, err := tx.q.Exec(ctx, `DELETE FROM chunks WHERE owner_kind = $1 AND owner_id = $2`,
			string(owner.Kind), owner.ID); err != nil {
			return mapError(err, what, false)
		}
		var initiativeArg *int64
		if initiative != 0 {
			initiativeArg = &initiative
		}
		for i, c := range chunks {
			c.Owner, c.InitiativeID, c.Seq = owner, initiative, i
			if len(c.Embedding) == 0 {
				c.Model, c.Embedding = "", nil
				if prev, ok := reuse[c.ContentHash]; ok {
					c.Model, c.Embedding = prev.Model, prev.Embedding
				}
			}
			if err := tx.q.QueryRow(ctx,
				`INSERT INTO chunks (owner_kind, owner_id, initiative_id, seq, text, content_hash, model, dims, embedding, words)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::real[]::vector, $10) RETURNING id`,
				string(owner.Kind), owner.ID, initiativeArg, c.Seq, c.Text, c.ContentHash,
				c.Model, len(c.Embedding), c.Embedding, indexedWords(c.Text)).Scan(&c.ID); err != nil {
				return mapError(err, what, false)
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
	if !holdable(string(owner.Kind)) {
		return nil, nil
	}
	return queryAll(ctx, s.q, fmt.Sprintf("listing chunks of %s %d", owner.Kind, owner.ID), scanChunk,
		`SELECT `+chunkColumns+` FROM chunks c WHERE c.owner_kind = $1 AND c.owner_id = $2 ORDER BY c.seq`,
		string(owner.Kind), owner.ID)
}

// SetEmbedding stores the model and vector of a chunk.
func (s *Store) SetEmbedding(ctx context.Context, chunkID int64, model string, vec []float32) error {
	what := fmt.Sprintf("setting embedding of chunk %d", chunkID)
	if len(vec) == 0 {
		return fmt.Errorf("%s: vector is empty: %w", what, domain.ErrInvalid)
	}
	if err := checkText(what, model); err != nil {
		return err
	}
	return s.write(ctx, func(tx *Store) error {
		tag, err := tx.q.Exec(ctx, `UPDATE chunks SET model = $1, dims = $2, embedding = $3::real[]::vector WHERE id = $4`,
			model, len(vec), vec, chunkID)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

func requireChunkProject(projectID int64, what string) error {
	if projectID == 0 {
		return fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	return nil
}

// holdableKinds leaves out the kinds PostgreSQL cannot hold, which no chunk has.
func holdableKinds(kinds []domain.Kind) []string {
	out := []string{}
	for _, k := range kinds {
		if holdable(string(k)) {
			out = append(out, string(k))
		}
	}
	return out
}

// chunkConditions returns the WHERE conditions of a filter, the project's first,
// assuming the chunks table is aliased c and joined with chunkOwners as o.
func chunkConditions(f store.ChunkFilter, args *queryArgs) []string {
	conds := []string{`o.project_id = ` + args.add(f.ProjectID)}
	if len(f.Kinds) > 0 {
		conds = append(conds, `c.owner_kind = ANY (`+args.add(holdableKinds(f.Kinds))+`)`)
	}
	if f.InitiativeID != 0 {
		conds = append(conds, `c.initiative_id = `+args.add(f.InitiativeID))
	}
	if f.ExcludeArchived {
		conds = append(conds, `NOT o.archived`)
	}
	return conds
}

const staleChunkCondition = ` FROM chunks c JOIN ` + chunkOwners + `
	WHERE o.project_id = $1 AND (c.embedding IS NULL OR c.model <> $2)`

// StaleChunks returns the project's chunks that need an embedding by the model.
func (s *Store) StaleChunks(ctx context.Context, projectID int64, model string, limit int) ([]store.Chunk, error) {
	const what = "listing stale chunks"
	if err := requireChunkProject(projectID, what); err != nil {
		return nil, err
	}
	if err := checkText(what, model); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.q, what, scanChunk,
		`SELECT `+chunkColumns+staleChunkCondition+` ORDER BY c.id LIMIT $3`,
		projectID, model, limitArg(max(limit, 0)))
}

// CountStaleChunks counts the project's chunks that need an embedding by the model.
func (s *Store) CountStaleChunks(ctx context.Context, projectID int64, model string) (int, error) {
	const what = "counting stale chunks"
	if err := requireChunkProject(projectID, what); err != nil {
		return 0, err
	}
	if err := checkText(what, model); err != nil {
		return 0, err
	}
	var n int
	if err := s.q.QueryRow(ctx, `SELECT COUNT(*)`+staleChunkCondition, projectID, model).Scan(&n); err != nil {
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
	if err := checkText(what, model); err != nil {
		return nil, err
	}
	var args queryArgs
	conds := chunkConditions(f, &args)
	conds = append(conds, `c.embedding IS NOT NULL`, `c.model = `+args.add(model))
	return queryAll(ctx, s.q, what, scanChunk,
		`SELECT `+chunkColumns+` FROM chunks c JOIN `+chunkOwners+`
		 WHERE `+strings.Join(conds, ` AND `)+` ORDER BY c.id`, args...)
}

// KeywordSearch returns the filtered chunks matching any word of the query,
// best first. Postgres matches and stems; the ranking is the shared BM25,
// because ts_rank does not weigh rare words above common ones.
func (s *Store) KeywordSearch(ctx context.Context, query string, f store.ChunkFilter, limit int) ([]store.KeywordHit, error) {
	const what = "searching chunks by keyword"
	if err := requireChunkProject(f.ProjectID, what); err != nil {
		return nil, err
	}
	words := keyword.Distinct(query)
	if len(words) == 0 {
		return nil, nil
	}
	var hits []store.KeywordHit
	err := s.inReadTx(ctx, func(tx *Store) error {
		ranking, err := tx.keywordCorpus(ctx, f, what)
		if err != nil {
			return err
		}
		for _, word := range words {
			matches, err := queryAll(ctx, tx.q, what, func(row pgx.Row) (keyword.Match, error) {
				var m keyword.Match
				err := row.Scan(&m.ID, &m.Count)
				return m, err
			}, termMatchQuery, searchWord(word), f.ProjectID)
			if err != nil {
				return err
			}
			ranking.AddWord(matches)
		}
		hits, err = tx.rankedHits(ctx, ranking.Best(limit), what)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// keywordCorpus reads every chunk of the filter's project, whatever else the
// filter says, so that narrowing it changes no score.
func (s *Store) keywordCorpus(ctx context.Context, f store.ChunkFilter, what string) (*keyword.Ranking, error) {
	var args queryArgs
	conds := chunkConditions(f, &args)
	// A project-wide document has no initiative, so a condition can be NULL.
	rows, err := s.q.Query(ctx,
		`SELECT c.id, char_length(c.text), COALESCE(`+strings.Join(conds, ` AND `)+`, false)
		 FROM chunks c JOIN `+chunkOwners+`
		 WHERE `+conds[0], args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	ranking := keyword.NewRanking()
	for rows.Next() {
		var id int64
		var length int
		var wanted bool
		if err := rows.Scan(&id, &length, &wanted); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		ranking.AddChunk(id, length, wanted)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return ranking, nil
}

// rankedHits loads the ranked chunks, without their embeddings.
func (s *Store) rankedHits(ctx context.Context, ranked []keyword.Hit, what string) ([]store.KeywordHit, error) {
	if len(ranked) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(ranked))
	for i, h := range ranked {
		ids[i] = h.ID
	}
	chunks, err := s.chunksByID(ctx, ids, what)
	if err != nil {
		return nil, err
	}
	hits := make([]store.KeywordHit, len(ranked))
	for i, h := range ranked {
		hits[i] = store.KeywordHit{Chunk: chunks[h.ID], Score: h.Score}
	}
	return hits, nil
}

// chunksByID loads the chunks with the IDs, without their embeddings.
func (s *Store) chunksByID(ctx context.Context, ids []int64, what string) (map[int64]store.Chunk, error) {
	chunks, err := queryAll(ctx, s.q, what, scanChunk,
		`SELECT id, owner_kind, owner_id, initiative_id, seq, text, content_hash, model, NULL::real[]
		 FROM chunks WHERE id = ANY ($1)`, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]store.Chunk, len(chunks))
	for _, c := range chunks {
		byID[c.ID] = c
	}
	return byID, nil
}
