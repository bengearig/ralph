package plansync

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/planfile"
)

// slugRename is a resource loaded under another slug than its file holds.
type slugRename struct {
	record   planfile.Record
	from, to string
	keptBy   string
}

type slugged struct {
	record planfile.Record
	// scope is the kind and, but for initiatives, the initiative's stable ID.
	scope     slugScope
	slug      string
	createdAt planfile.Time
	set       func(string) planfile.Record
}

type slugScope struct {
	kind       planfile.Kind
	initiative string
}

func (p planRecords) slugged() []slugged {
	var out []slugged
	for i := range p.initiatives {
		r := &p.initiatives[i]
		out = append(out, slugged{*r, slugScope{planfile.KindInitiative, ""}, r.Slug, r.CreatedAt,
			func(slug string) planfile.Record { r.Slug = slug; return *r }})
	}
	for i := range p.milestones {
		r := &p.milestones[i]
		out = append(out, slugged{*r, slugScope{planfile.KindMilestone, r.Initiative}, r.Slug, r.CreatedAt,
			func(slug string) planfile.Record { r.Slug = slug; return *r }})
	}
	for i := range p.documents {
		r := &p.documents[i]
		out = append(out, slugged{*r, slugScope{planfile.KindDocument, r.Initiative}, r.Slug, r.CreatedAt,
			func(slug string) planfile.Record { r.Slug = slug; return *r }})
	}
	return out
}

// renameSlugs makes the slugs unique in their scopes, which two clones can break
// by each adding one. The resource with the earlier creation time, then the
// smaller stable ID, keeps a shared slug. An invalid slug is left for build to
// refuse.
func (p planRecords) renameSlugs() []slugRename {
	all := p.slugged()
	slices.SortStableFunc(all, func(a, b slugged) int {
		return cmp.Or(a.createdAt.Compare(b.createdAt.Time), strings.Compare(a.record.Key(), b.record.Key()))
	})
	// A new slug must be one that no file of the scope holds.
	taken := map[slugScope]map[string]bool{}
	for _, s := range all {
		if taken[s.scope] == nil {
			taken[s.scope] = map[string]bool{}
		}
		taken[s.scope][s.slug] = true
	}
	keepers := map[slugScope]map[string]string{}
	var out []slugRename
	for _, s := range all {
		if domain.ValidateSlug(s.slug) != nil {
			continue
		}
		if keepers[s.scope] == nil {
			keepers[s.scope] = map[string]string{}
		}
		keeper, shared := keepers[s.scope][s.slug]
		if !shared {
			keepers[s.scope][s.slug] = pathOf(s.record)
			continue
		}
		to := s.slug
		for n := 2; taken[s.scope][to]; n++ {
			to = domain.SuffixSlug(s.slug, n)
		}
		taken[s.scope][to] = true
		out = append(out, slugRename{record: s.set(to), from: s.slug, to: to, keptBy: keeper})
	}
	return out
}

func renameWarnings(renames []slugRename) []string {
	var out []string
	for _, r := range renames {
		out = append(out, fmt.Sprintf("%s: the slug %q is also used by %s; loaded as %q, run %s plan export to publish it",
			pathOf(r.record), r.from, r.keptBy, r.to, names.Binary))
	}
	return out
}

// reencoded returns the files as they are after the renames.
func reencoded(files []planfile.File, renames []slugRename) ([]planfile.File, error) {
	out := slices.Clone(files)
	for _, r := range renames {
		data, err := planfile.Encode(r.record)
		if err != nil {
			return nil, invalid(r.record, err)
		}
		i := slices.IndexFunc(out, func(f planfile.File) bool { return f.Kind == r.record.Kind() && f.Key == r.record.Key() })
		out[i].Data = data
	}
	return out, nil
}
