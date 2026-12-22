package plansync

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// OriginsFromIDFiles returns the display numbers that the ID files of other
// clones give the resources that exist here. An entry that does not resolve, or
// does not hold an ID of its kind, is left out.
func OriginsFromIDFiles(files []planfile.IDFile, ownStoreID string, stableToLocal func(planfile.Kind, string) (int64, bool)) []store.OriginID {
	var out []store.OriginID
	for _, f := range files {
		if f.Store == ownStoreID {
			continue
		}
		for _, e := range f.Entries {
			kind, display, ok := parseEntry(e)
			if !ok {
				continue
			}
			if id, ok := stableToLocal(e.Kind, e.StableID); ok {
				out = append(out, store.OriginID{Kind: kind, EntityID: id, StoreID: f.Store, Display: display})
			}
		}
	}
	return out
}

func parseEntry(e planfile.IDEntry) (domain.Kind, int64, bool) {
	i := slices.IndexFunc(numberedKinds, func(k numberedKind) bool { return k.file == e.Kind })
	if i < 0 {
		return "", 0, false
	}
	kind := numberedKinds[i].domain
	num, err := domain.ParseID(kind, e.Display)
	if err != nil || !strings.HasPrefix(e.Display, kind.Prefix()+"-") {
		return "", 0, false
	}
	return kind, num, true
}

// localNumbers returns the display numbers of the project's resources.
func localNumbers(ctx context.Context, st store.Store, projectID int64) (map[planfile.Kind]map[string]int64, error) {
	c := &collector{ctx: ctx, st: st, projectID: projectID}
	if err := c.collect(); err != nil {
		return nil, err
	}
	out := map[planfile.Kind]map[string]int64{}
	for _, e := range c.entries {
		if _, num, ok := parseEntry(e); ok {
			if out[e.Kind] == nil {
				out[e.Kind] = map[string]int64{}
			}
			out[e.Kind][e.StableID] = num
		}
	}
	return out, nil
}

// replaceOrigins makes the project's origin rows exactly those the ID files give.
func replaceOrigins(ctx context.Context, st store.Store, projectID int64, files []planfile.IDFile, numbers map[planfile.Kind]map[string]int64) error {
	ownID, err := store.StoreID(ctx, st)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	rows := OriginsFromIDFiles(files, ownID, func(k planfile.Kind, stable string) (int64, bool) {
		id, ok := numbers[k][stable]
		return id, ok
	})
	old, err := st.ListOriginIDsByProject(ctx, projectID)
	if err != nil {
		return err
	}
	key := func(o store.OriginID) store.OriginID { o.Display = 0; return o }
	kept := map[store.OriginID]bool{}
	for _, o := range rows {
		kept[key(o)] = true
	}
	gone := slices.DeleteFunc(old, func(o store.OriginID) bool { return kept[key(o)] })
	if err := st.DeleteOriginIDs(ctx, gone); err != nil {
		return err
	}
	return st.SaveOriginIDs(ctx, rows)
}
