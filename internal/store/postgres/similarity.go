package postgres

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/similarity"
)

const (
	// pgvector holds no longer vector.
	maxVectorDimensions = 16000
	// The nearest chunks read per wanted owner, so that owners with several near
	// chunks still fill the limit.
	nearestPerOwner = 5
	minNearest      = 40
	// pgvector sums in single precision, so scores closer than this may be in
	// another order in the database.
	tieMargin = 1e-4
)

// SimilarChunks ranks the chunks nearest the query, which a vector index of its
// length finds, and scans every filtered chunk of that length when they do not
// settle the result.
func (s *Store) SimilarChunks(ctx context.Context, model string, query []float32, f store.ChunkFilter, limit int) ([]store.SimilarHit, error) {
	const what = "searching chunks by similarity"
	if err := requireChunkProject(f.ProjectID, what); err != nil {
		return nil, err
	}
	if err := checkText(what, model); err != nil {
		return nil, err
	}
	if err := similarity.Check(query, limit); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	score := func(row pgx.Row) (store.SimilarHit, error) {
		var h store.SimilarHit
		var kind string
		var vec []float32
		err := row.Scan(&h.Chunk.ID, &kind, &h.Chunk.Owner.ID, &vec)
		h.Chunk.Owner.Kind = domain.Kind(kind)
		h.Score = similarity.Cosine(query, vec)
		return h, err
	}
	var hits []store.SimilarHit
	err := s.inReadTx(ctx, func(tx *Store) error {
		settled := false
		// A zero vector has no cosine distance to order by.
		if limit > 0 && len(query) <= maxVectorDimensions && slices.ContainsFunc(query, func(x float32) bool { return x != 0 }) {
			k := max(min(limit, math.MaxInt/nearestPerOwner)*nearestPerOwner, minNearest)
			sql, args := nearestQuery(model, query, f, k)
			near, err := queryAll(ctx, tx.q, what, score, sql, args...)
			if err != nil {
				return err
			}
			hits, settled = rankNearest(near, limit, k)
		}
		if !settled {
			var args queryArgs
			conds := similarConditions(model, len(query), f, &args)
			all, err := queryAll(ctx, tx.q, what, score, similarSelect+strings.Join(conds, ` AND `), args...)
			if err != nil {
				return err
			}
			hits = similarity.BestPerOwner(all, limit)
		}
		ids := make([]int64, len(hits))
		for i, h := range hits {
			ids[i] = h.Chunk.ID
		}
		chunks, err := tx.chunksByID(ctx, ids, what)
		if err != nil {
			return err
		}
		for i := range hits {
			hits[i].Chunk = chunks[hits[i].Chunk.ID]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// rankNearest ranks the owners of the k nearest chunks and reports whether no
// chunk beyond them can change the result.
func rankNearest(near []store.SimilarHit, limit, k int) ([]store.SimilarHit, bool) {
	hits := similarity.BestPerOwner(near, limit)
	if len(hits) < limit {
		return hits, false
	}
	if len(near) < k {
		return hits, true
	}
	lowest := near[0].Score
	for _, h := range near {
		lowest = min(lowest, h.Score)
	}
	// A zero vector scores 0 here and sorts last in the database.
	return hits, hits[limit-1].Score > max(lowest, 0)+tieMargin
}

const similarSelect = `SELECT c.id, c.owner_kind, c.owner_id, c.embedding::real[] FROM chunks c WHERE `

// nearestQuery selects the k filtered chunks nearest the query. The length is
// written into the text, because with a parameter a generic plan cannot use the
// partial index of that length.
func nearestQuery(model string, query []float32, f store.ChunkFilter, k int) (string, []any) {
	var args queryArgs
	conds := similarConditions(model, len(query), f, &args)
	vector := fmt.Sprintf(`vector(%d)`, len(query))
	sql := similarSelect + strings.Join(conds, ` AND `) +
		` ORDER BY c.embedding::` + vector + ` <=> ` + args.add(query) + `::real[]::` + vector +
		` LIMIT ` + args.add(k)
	return sql, args
}

// similarConditions selects the filtered chunks c embedded by the model with
// vectors of the length. It tests each owner with EXISTS rather than joining
// chunkOwners, which can keep the planner from the vector index.
func similarConditions(model string, dims int, f store.ChunkFilter, args *queryArgs) []string {
	conds := []string{fmt.Sprintf(`c.dims = %d`, dims), `c.model = ` + args.add(model)}
	project := args.add(f.ProjectID)
	var current, currentDocument string
	if f.ExcludeArchived {
		current = ` AND i.archived_at IS NULL`
		currentDocument = ` AND d.archived_at IS NULL AND i.archived_at IS NULL`
	}
	conds = append(conds, fmt.Sprintf(`(
		(c.owner_kind = 'initiative' AND EXISTS (SELECT 1 FROM initiatives i
			WHERE i.id = c.owner_id AND i.project_id = %[1]s%[2]s))
		OR (c.owner_kind = 'milestone' AND EXISTS (SELECT 1 FROM milestones m JOIN initiatives i ON i.id = m.initiative_id
			WHERE m.id = c.owner_id AND i.project_id = %[1]s%[2]s))
		OR (c.owner_kind = 'task' AND EXISTS (SELECT 1 FROM tasks t JOIN milestones m ON m.id = t.milestone_id
			JOIN initiatives i ON i.id = m.initiative_id WHERE t.id = c.owner_id AND i.project_id = %[1]s%[2]s))
		OR (c.owner_kind = 'document' AND EXISTS (SELECT 1 FROM documents d LEFT JOIN initiatives i ON i.id = d.initiative_id
			WHERE d.id = c.owner_id AND d.project_id = %[1]s%[3]s)))`, project, current, currentDocument))
	if len(f.Kinds) > 0 {
		conds = append(conds, `c.owner_kind = ANY (`+args.add(holdableKinds(f.Kinds))+`)`)
	}
	if f.InitiativeID != 0 {
		conds = append(conds, `c.initiative_id = `+args.add(f.InitiativeID))
	}
	return conds
}

// HasEmbeddedChunks reports whether a filtered chunk is embedded by the model.
func (s *Store) HasEmbeddedChunks(ctx context.Context, model string, f store.ChunkFilter) (bool, error) {
	const what = "looking for embedded chunks"
	if err := requireChunkProject(f.ProjectID, what); err != nil {
		return false, err
	}
	if err := checkText(what, model); err != nil {
		return false, err
	}
	var args queryArgs
	conds := chunkConditions(f, &args)
	conds = append(conds, `c.embedding IS NOT NULL`, `c.model = `+args.add(model))
	var found bool
	if err := s.q.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM chunks c JOIN `+chunkOwners+`
		 WHERE `+strings.Join(conds, ` AND `)+`)`, args...).Scan(&found); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return found, nil
}
