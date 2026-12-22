package service

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/planfile"
)

// A slug is unique in its scope: the project for initiatives, the initiative
// for milestones, and the initiative or the project for documents. Scopes are
// named by the initiative's stable ID, empty for the project.

type slugClaim struct {
	kind            planfile.Kind
	stableID, scope string
	want            string
	createdAt       time.Time
}

type slugScope struct {
	kind  planfile.Kind
	scope string
}

type takenSlugs map[slugScope]map[string]bool

func (t takenSlugs) add(k slugScope, slug string) {
	if t[k] == nil {
		t[k] = map[string]bool{}
	}
	t[k][slug] = true
}

// free returns slug, or the first of slug-2, slug-3 and so on not taken.
func (t takenSlugs) free(k slugScope, slug string) string {
	out := slug
	for n := 2; t[k][out]; n++ {
		out = domain.SuffixSlug(slug, n)
	}
	return out
}

func placeholderSlug(stableID string) string { return "tmp-" + stableID }

// currentSlugs returns the stored slug and scope of every resource of the kind.
func (a *planApplier) currentSlugs(kind planfile.Kind) map[string]slugClaim {
	stableOf := map[int64]string{}
	for sid, i := range a.initiatives {
		stableOf[i.ID] = sid
	}
	out := map[string]slugClaim{}
	switch kind {
	case planfile.KindInitiative:
		for sid, i := range a.initiatives {
			out[sid] = slugClaim{kind: kind, stableID: sid, want: i.Slug}
		}
	case planfile.KindMilestone:
		for sid, m := range a.milestones {
			out[sid] = slugClaim{kind: kind, stableID: sid, scope: stableOf[m.InitiativeID], want: m.Slug}
		}
	case planfile.KindDocument:
		for sid, d := range a.documents {
			c := slugClaim{kind: kind, stableID: sid, want: d.Slug}
			if d.InitiativeID != nil {
				c.scope = stableOf[*d.InitiativeID]
			}
			out[sid] = c
		}
	}
	return out
}

var slugKinds = []planfile.Kind{planfile.KindInitiative, planfile.KindMilestone, planfile.KindDocument}

// incomingClaim is the slug and scope the entry gives its resource, starting
// from the current ones.
func incomingClaim(e *planEntry, current slugClaim) slugClaim {
	c := current
	c.kind, c.stableID, c.createdAt = e.Kind, e.StableID, e.createdAt()
	switch r := e.Record.(type) {
	case planfile.Initiative:
		if e.changes("slug") {
			c.want = r.Slug
		}
	case planfile.Milestone:
		if e.changes("slug") {
			c.want = r.Slug
		}
		if e.changes("initiative") {
			c.scope = r.Initiative
		}
	case planfile.Document:
		if e.changes("slug") {
			c.want = r.Slug
		}
		if e.changes("initiative") {
			c.scope = r.Initiative
		}
	}
	return c
}

// planSlugs resolves every incoming slug against the state the plan ends in.
func (a *planApplier) planSlugs() error {
	a.slugs = map[string]string{}
	taken := takenSlugs{}
	var claims []slugClaim
	for _, kind := range slugKinds {
		current := a.currentSlugs(kind)
		moving := map[string]bool{}
		for _, e := range a.writes[kind] {
			was := current[e.StableID]
			c := incomingClaim(e, was)
			if e.Action == PlanUpdate && c.want == was.want && c.scope == was.scope {
				continue
			}
			if err := domain.ValidateSlug(c.want); err != nil {
				return e.fail(err)
			}
			moving[e.StableID] = true
			claims = append(claims, c)
		}
		for _, e := range a.deletes[kind] {
			moving[e.StableID] = true
		}
		for sid, c := range current {
			if !moving[sid] {
				taken.add(slugScope{kind, c.scope}, c.want)
			}
		}
	}
	slices.SortFunc(claims, func(x, y slugClaim) int {
		return cmp.Or(x.createdAt.Compare(y.createdAt), strings.Compare(x.stableID, y.stableID))
	})
	for _, c := range claims {
		k := slugScope{c.kind, c.scope}
		final := taken.free(k, c.want)
		taken.add(k, final)
		a.slugs[c.stableID] = final
		if final != c.want {
			a.res.Renamed = append(a.res.Renamed, Rename{Kind: c.kind, StableID: c.stableID, From: c.want, To: final})
		}
	}
	return nil
}

// placeholders frees the slug of every stored resource whose slug or scope
// changes, or that is to be deleted, so the writes can happen in any order.
// The final write of each records its event.
func (a *planApplier) placeholders() error {
	for _, kind := range slugKinds {
		current := a.currentSlugs(kind)
		var free []string
		for _, e := range a.writes[kind] {
			if _, changes := a.slugs[e.StableID]; changes && e.Action == PlanUpdate {
				free = append(free, e.StableID)
			}
		}
		for _, e := range a.deletes[kind] {
			if _, ok := current[e.StableID]; ok {
				free = append(free, e.StableID)
			}
		}
		for _, sid := range free {
			slug := placeholderSlug(sid)
			a.tx.shownSlugs[slug] = current[sid].want
			if err := a.writeSlug(kind, sid, slug); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *planApplier) writeSlug(kind planfile.Kind, stableID, slug string) error {
	switch kind {
	case planfile.KindInitiative:
		i := a.initiatives[stableID]
		i.Slug = slug
		if err := a.tx.store.UpdateInitiative(a.ctx, &i); err != nil {
			return err
		}
		a.initiatives[stableID] = i
	case planfile.KindMilestone:
		m := a.milestones[stableID]
		m.Slug = slug
		if err := a.tx.store.UpdateMilestone(a.ctx, &m); err != nil {
			return err
		}
		a.milestones[stableID] = m
	case planfile.KindDocument:
		d := a.documents[stableID]
		d.Slug = slug
		if err := a.tx.store.UpdateDocument(a.ctx, &d); err != nil {
			return err
		}
		a.documents[stableID] = d
	}
	return nil
}

// restoreSlugs gives each resource whose delete was refused its slug back, or
// the next free suffix when an incoming resource claimed it.
func (a *planApplier) restoreSlugs(refused []*planEntry) error {
	for _, kind := range slugKinds {
		var pending []string
		for _, e := range refused {
			if e.Kind == kind {
				pending = append(pending, e.StableID)
			}
		}
		if len(pending) == 0 {
			continue
		}
		current := a.currentSlugs(kind)
		taken := takenSlugs{}
		for _, c := range current {
			taken.add(slugScope{kind, c.scope}, c.want)
		}
		// Those whose own slug is free go first, so no suffix takes it.
		var claimed []string
		for _, sid := range pending {
			k := slugScope{kind, current[sid].scope}
			was := a.tx.shownSlugs[current[sid].want]
			if taken[k][was] {
				claimed = append(claimed, sid)
				continue
			}
			taken.add(k, was)
			if err := a.writeSlug(kind, sid, was); err != nil {
				return err
			}
		}
		for _, sid := range claimed {
			k := slugScope{kind, current[sid].scope}
			was := a.tx.shownSlugs[current[sid].want]
			final := taken.free(k, was)
			taken.add(k, final)
			if err := a.writeSlug(kind, sid, final); err != nil {
				return err
			}
			a.res.Renamed = append(a.res.Renamed, Rename{Kind: kind, StableID: sid, From: was, To: final})
			if err := a.recordRenamed(kind, sid); err != nil {
				return err
			}
		}
	}
	return nil
}

// recordRenamed records the update of a resource that only changed its slug.
func (a *planApplier) recordRenamed(kind planfile.Kind, stableID string) error {
	switch kind {
	case planfile.KindInitiative:
		i := a.initiatives[stableID]
		return a.tx.record(a.ctx, event.InitiativeUpdated, domain.KindInitiative, i.ID, initiativeView(i), event.Change{})
	case planfile.KindMilestone:
		return a.recordMilestone(event.MilestoneUpdated, stableID, "")
	case planfile.KindDocument:
		return a.recordDocument(event.DocumentUpdated, a.documents[stableID], "")
	}
	return nil
}
