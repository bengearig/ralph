package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func listDocuments(t *testing.T, st store.Store, f store.DocumentFilter) []domain.Document {
	t.Helper()
	list, err := st.ListDocuments(t.Context(), f)
	noErr(t, "ListDocuments", err)
	return list
}

func getDocument(t *testing.T, st store.Store, id int64) domain.Document {
	t.Helper()
	d, err := st.GetDocument(t.Context(), id)
	noErr(t, "GetDocument", err)
	return d
}

var documentCases = []Case{
	{
		Name:   "create-assigns-identity-in-both-scopes",
		Covers: []string{"CreateDocument", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			for name, scope := range map[string]*int64{"project-wide": nil, "initiative": &i.ID} {
				d := documentValue(p.ID, scope)
				noErr(t, name, st.CreateDocument(t.Context(), &d))
				checkStamped(t, name, d.ID, d.StableID, d.CreatedAt, d.UpdatedAt)
				sameValue(t, name, getDocument(t, st, d.ID), d)
			}
		},
	},
	{
		Name:   "create-keeps-given-stable-id-and-refuses-a-duplicate",
		Covers: []string{"CreateDocument", "GetDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			d := documentValue(p.ID, nil)
			d.StableID = newStableID(t)
			noErr(t, "CreateDocument", st.CreateDocument(t.Context(), &d))
			if got := getDocument(t, st, d.ID); got.StableID != d.StableID {
				t.Fatalf("StableID = %q, want %q", got.StableID, d.StableID)
			}

			dup := documentValue(p.ID, nil)
			dup.StableID = d.StableID
			wantErr(t, "CreateDocument duplicate", st.CreateDocument(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), []int64{d.ID})
		},
	},
	{
		Name:   "create-validation-failure-writes-nothing",
		Covers: []string{"CreateDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			invalid := map[string]func(*domain.Document){
				"unknown kind":           func(d *domain.Document) { d.Kind = "essay" },
				"empty slug":             func(d *domain.Document) { d.Slug = "" },
				"slug not slug":          func(d *domain.Document) { d.Slug = "Not A Slug" },
				"blank title":            func(d *domain.Document) { d.Title = "" },
				"origin with initiative": func(d *domain.Document) { d.InitiativeID, d.OriginInitiativeID = &i.ID, &i.ID },
				"malformed stable ID":    func(d *domain.Document) { d.StableID = "nope" },
			}
			for name, mutate := range invalid {
				d := documentValue(p.ID, nil)
				mutate(&d)
				wantErr(t, name, st.CreateDocument(t.Context(), &d), domain.ErrInvalid)
			}
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "create-with-a-missing-parent-gives-not-found",
		Covers: []string{"CreateDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)

			noProject := documentValue(987654, nil)
			wantErr(t, "missing project", st.CreateDocument(t.Context(), &noProject), store.ErrNotFound)
			noInitiative := documentValue(p.ID, ptr(987654))
			wantErr(t, "missing initiative", st.CreateDocument(t.Context(), &noInitiative), store.ErrNotFound)
			noOrigin := documentValue(p.ID, nil)
			noOrigin.OriginInitiativeID = ptr(987654)
			wantErr(t, "missing origin initiative", st.CreateDocument(t.Context(), &noOrigin), store.ErrNotFound)

			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), nil)
		},
	},
	{
		Name:   "project-wide-slug-is-unique-in-the-project",
		Covers: []string{"CreateDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			first := newDocument(t, st, p.ID, nil)

			dup := documentValue(p.ID, nil)
			dup.Slug = first.Slug
			wantErr(t, "same project", st.CreateDocument(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), []int64{first.ID})

			elsewhere := documentValue(other.ID, nil)
			elsewhere.Slug = first.Slug
			noErr(t, "other project", st.CreateDocument(t.Context(), &elsewhere))
		},
	},
	{
		Name:   "initiative-slug-is-unique-in-the-initiative",
		Covers: []string{"CreateDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			first := newDocument(t, st, p.ID, &a.ID)

			dup := documentValue(p.ID, &a.ID)
			dup.Slug = first.Slug
			wantErr(t, "same initiative", st.CreateDocument(t.Context(), &dup), store.ErrConflict)
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, InitiativeID: a.ID})), []int64{first.ID})

			elsewhere := documentValue(p.ID, &b.ID)
			elsewhere.Slug = first.Slug
			noErr(t, "other initiative", st.CreateDocument(t.Context(), &elsewhere))
		},
	},
	{
		Name:   "the-same-slug-is-allowed-in-different-scopes",
		Covers: []string{"CreateDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			wide := newDocument(t, st, p.ID, nil)

			inInitiative := documentValue(p.ID, &i.ID)
			inInitiative.Slug = wide.Slug
			noErr(t, "initiative document with a project-wide slug", st.CreateDocument(t.Context(), &inInitiative))

			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), []int64{wide.ID, inInitiative.ID})
		},
	},
	{
		Name:   "get-a-missing-document-gives-not-found",
		Covers: []string{"GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.GetDocument(t.Context(), 987654)
			wantErr(t, "GetDocument", err, store.ErrNotFound)
		},
	},
	{
		Name:   "update-writes-the-editable-fields-only",
		Covers: []string{"UpdateDocument", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			other := newProject(t, st)
			before := newDocument(t, st, p.ID, nil)

			edit := before
			edit.Kind = domain.DocDecision
			edit.Slug = unique("renamed")
			edit.Title = "Retitled"
			edit.Body = "Rewritten body"
			edit.StableID = newStableID(t)
			edit.ProjectID = other.ID
			edit.InitiativeID = &i.ID
			edit.CreatedAt = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			noErr(t, "UpdateDocument", st.UpdateDocument(t.Context(), &edit))

			got := getDocument(t, st, before.ID)
			notBefore(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)
			want := before
			want.Kind, want.Slug, want.Title, want.Body = edit.Kind, edit.Slug, edit.Title, edit.Body
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "document", got, want)
		},
	},
	{
		Name:   "update-validation-failure-writes-nothing",
		Covers: []string{"UpdateDocument", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			before := newDocument(t, st, p.ID, nil)
			edit := before
			edit.Kind = "essay"
			wantErr(t, "UpdateDocument", st.UpdateDocument(t.Context(), &edit), domain.ErrInvalid)
			sameValue(t, "document", getDocument(t, st, before.ID), before)
		},
	},
	{
		Name:   "update-refuses-a-slug-taken-in-its-scope",
		Covers: []string{"UpdateDocument", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			first := newDocument(t, st, p.ID, &i.ID)
			second := newDocument(t, st, p.ID, &i.ID)
			edit := second
			edit.Slug = first.Slug
			wantErr(t, "UpdateDocument", st.UpdateDocument(t.Context(), &edit), store.ErrConflict)
			sameValue(t, "document", getDocument(t, st, second.ID), second)
		},
	},
	{
		Name:   "update-a-missing-document-gives-not-found",
		Covers: []string{"UpdateDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			d := documentValue(p.ID, nil)
			d.ID = 987654
			wantErr(t, "UpdateDocument", st.UpdateDocument(t.Context(), &d), store.ErrNotFound)
		},
	},
	{
		Name:   "archive-and-unarchive-leave-updated-at-alone",
		Covers: []string{"SetDocumentArchived", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			before := newDocument(t, st, p.ID, nil)

			noErr(t, "archive", st.SetDocumentArchived(t.Context(), before.ID, archivedAt))
			got := getDocument(t, st, before.ID)
			sameTime(t, "ArchivedAt", got.ArchivedAt, archivedAt)
			sameTime(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)

			noErr(t, "unarchive", st.SetDocumentArchived(t.Context(), before.ID, time.Time{}))
			sameValue(t, "document", getDocument(t, st, before.ID), before)
		},
	},
	{
		Name:   "archive-a-missing-document-gives-not-found",
		Covers: []string{"SetDocumentArchived"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetDocumentArchived", st.SetDocumentArchived(t.Context(), 987654, archivedAt), store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-ascending-id-within-a-project",
		Covers: []string{"ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			var want []int64
			for n := range 4 {
				var scope *int64
				if n%2 == 1 {
					scope = &i.ID
				}
				want = append(want, newDocument(t, st, p.ID, scope).ID)
				newDocument(t, st, other.ID, nil)
			}
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), want)
		},
	},
	{
		Name:   "list-filters-by-scope-and-kind",
		Covers: []string{"ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			wide := newDocument(t, st, p.ID, nil)
			inA := newDocument(t, st, p.ID, &a.ID)
			inB := documentValue(p.ID, &b.ID)
			inB.Kind = domain.DocDecision
			noErr(t, "CreateDocument", st.CreateDocument(t.Context(), &inB))

			wantIDs(t, "project-wide only", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, ProjectOnly: true})), []int64{wide.ID})
			wantIDs(t, "initiative a", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, InitiativeID: a.ID})), []int64{inA.ID})
			wantIDs(t, "initiative b", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, InitiativeID: b.ID})), []int64{inB.ID})
			wantIDs(t, "kind", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, Kind: domain.DocDecision})), []int64{inB.ID})
			wantIDs(t, "kind and scope", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, ProjectOnly: true, Kind: domain.DocDecision})), nil)
		},
	},
	{
		Name:   "list-can-exclude-archived-documents-and-those-of-archived-initiatives",
		Covers: []string{"ListDocuments", "SetDocumentArchived", "SetInitiativeArchived"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			live := newInitiative(t, st, p.ID)
			archived := newInitiative(t, st, p.ID)
			wide := newDocument(t, st, p.ID, nil)
			wideArchived := newDocument(t, st, p.ID, nil)
			inLive := newDocument(t, st, p.ID, &live.ID)
			inArchived := newDocument(t, st, p.ID, &archived.ID)
			noErr(t, "SetDocumentArchived", st.SetDocumentArchived(t.Context(), wideArchived.ID, archivedAt))
			noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), archived.ID, archivedAt))

			wantIDs(t, "all", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})),
				[]int64{wide.ID, wideArchived.ID, inLive.ID, inArchived.ID})
			wantIDs(t, "live", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID, ExcludeArchived: true})),
				[]int64{wide.ID, inLive.ID})
		},
	},
	{
		Name:   "list-needs-a-project-id",
		Covers: []string{"ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.ListDocuments(t.Context(), store.DocumentFilter{})
			wantErr(t, "ListDocuments", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "scope-moves-a-document-into-an-initiative",
		Covers: []string{"SetDocumentScope", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newDocument(t, st, p.ID, nil)

			noErr(t, "SetDocumentScope", st.SetDocumentScope(t.Context(), before.ID, &i.ID, nil, ""))
			got := getDocument(t, st, before.ID)
			notBefore(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)
			want := before
			want.InitiativeID = &i.ID
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "document", got, want)
		},
	},
	{
		Name:   "scope-moves-a-document-to-project-wide-with-an-origin-and-a-new-slug",
		Covers: []string{"SetDocumentScope", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newDocument(t, st, p.ID, &i.ID)

			slug := unique("promoted")
			noErr(t, "SetDocumentScope", st.SetDocumentScope(t.Context(), before.ID, nil, &i.ID, slug))
			got := getDocument(t, st, before.ID)
			notBefore(t, "UpdatedAt", got.UpdatedAt, before.UpdatedAt)
			want := before
			want.InitiativeID = nil
			want.OriginInitiativeID = &i.ID
			want.Slug = slug
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "document", got, want)
		},
	},
	{
		Name:   "scope-allows-a-slug-used-in-another-scope",
		Covers: []string{"SetDocumentScope", "CreateDocument", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a := newInitiative(t, st, p.ID)
			b := newInitiative(t, st, p.ID)
			inA := newDocument(t, st, p.ID, &a.ID)
			inB := documentValue(p.ID, &b.ID)
			inB.Slug = inA.Slug
			noErr(t, "CreateDocument", st.CreateDocument(t.Context(), &inB))

			noErr(t, "SetDocumentScope", st.SetDocumentScope(t.Context(), inB.ID, nil, &b.ID, ""))
			got := getDocument(t, st, inB.ID)
			if got.InitiativeID != nil || got.Slug != inA.Slug {
				t.Fatalf("document = %+v, want project-wide with slug %q", got, inA.Slug)
			}
		},
	},
	{
		Name:   "scope-refuses-a-slug-taken-in-the-new-scope",
		Covers: []string{"SetDocumentScope", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			wide := newDocument(t, st, p.ID, nil)
			mover := documentValue(p.ID, &i.ID)
			mover.Slug = wide.Slug
			noErr(t, "CreateDocument", st.CreateDocument(t.Context(), &mover))
			taker := newDocument(t, st, p.ID, nil)

			err := st.SetDocumentScope(t.Context(), mover.ID, nil, &i.ID, "")
			wantErr(t, "kept slug taken", err, store.ErrConflict)
			err = st.SetDocumentScope(t.Context(), mover.ID, nil, &i.ID, taker.Slug)
			wantErr(t, "given slug taken", err, store.ErrConflict)
			sameValue(t, "document", getDocument(t, st, mover.ID), mover)
		},
	},
	{
		Name:   "scope-with-a-missing-document-or-initiative-gives-not-found",
		Covers: []string{"SetDocumentScope", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			i := newInitiative(t, st, p.ID)
			before := newDocument(t, st, p.ID, nil)

			wantErr(t, "missing document", st.SetDocumentScope(t.Context(), 987654, &i.ID, nil, ""), store.ErrNotFound)
			wantErr(t, "missing initiative", st.SetDocumentScope(t.Context(), before.ID, ptr(987654), nil, ""), store.ErrNotFound)
			sameValue(t, "document", getDocument(t, st, before.ID), before)
		},
	},
	{
		Name:   "delete-removes-the-document",
		Covers: []string{"DeleteDocument", "GetDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			keep := newDocument(t, st, p.ID, nil)
			gone := newDocument(t, st, p.ID, nil)
			noErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), gone.ID))
			_, err := st.GetDocument(t.Context(), gone.ID)
			wantErr(t, "GetDocument", err, store.ErrNotFound)
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})), []int64{keep.ID})
		},
	},
	{
		Name:   "delete-a-missing-document-gives-not-found",
		Covers: []string{"DeleteDocument"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), 987654), store.ErrNotFound)
		},
	},
	{
		Name:   "deleting-an-initiative-deletes-its-documents-and-clears-origins",
		Covers: []string{"DeleteInitiative", "CreateDocument", "GetDocument", "ListDocuments"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			gone := newInitiative(t, st, p.ID)
			keep := newInitiative(t, st, p.ID)
			inGone := newDocument(t, st, p.ID, &gone.ID)
			inKeep := newDocument(t, st, p.ID, &keep.ID)
			unrelated := newDocument(t, st, p.ID, nil)
			promoted := documentValue(p.ID, nil)
			promoted.OriginInitiativeID = &gone.ID
			noErr(t, "CreateDocument promoted", st.CreateDocument(t.Context(), &promoted))
			promotedKept := documentValue(p.ID, nil)
			promotedKept.OriginInitiativeID = &keep.ID
			noErr(t, "CreateDocument promoted from the kept initiative", st.CreateDocument(t.Context(), &promotedKept))

			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), gone.ID))

			_, err := st.GetDocument(t.Context(), inGone.ID)
			wantErr(t, "initiative document", err, store.ErrNotFound)

			got := getDocument(t, st, promoted.ID)
			if got.OriginInitiativeID != nil || got.InitiativeID != nil {
				t.Fatalf("promoted document = %+v, want it project-wide with no origin", got)
			}
			want := promoted
			want.OriginInitiativeID = nil
			want.UpdatedAt = got.UpdatedAt
			sameValue(t, "promoted document", got, want)

			if kept := getDocument(t, st, promotedKept.ID); kept.OriginInitiativeID == nil || *kept.OriginInitiativeID != keep.ID {
				t.Fatalf("origin of the other promoted document = %v, want %d", kept.OriginInitiativeID, keep.ID)
			}
			wantIDs(t, "documents", documentIDs(listDocuments(t, st, store.DocumentFilter{ProjectID: p.ID})),
				[]int64{inKeep.ID, unrelated.ID, promoted.ID, promotedKept.ID})
		},
	},
	{
		Name:   "create-keeps-a-given-creation-time-and-stable-id",
		Covers: []string{"CreateDocument", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			d := documentValue(newProject(t, st).ID, nil)
			d.StableID, d.CreatedAt = newStableID(t), givenTime
			sid := d.StableID
			noErr(t, "CreateDocument", st.CreateDocument(t.Context(), &d))
			got := getDocument(t, st, d.ID)
			sameValue(t, "document", got, d)
			checkGiven(t, got.StableID, sid, got.CreatedAt, got.UpdatedAt)
		},
	},
	{
		Name:   "set-created-at-changes-only-the-creation-time",
		Covers: []string{"SetCreatedAt", "GetDocument"},
		Run: func(t *testing.T, st store.Store) {
			before := newDocument(t, st, newProject(t, st).ID, nil)
			noErr(t, "SetCreatedAt", st.SetCreatedAt(t.Context(), domain.KindDocument, before.ID, givenTime))
			want := before
			want.CreatedAt = givenTime
			sameValue(t, "document", getDocument(t, st, before.ID), want)
		},
	},
}
