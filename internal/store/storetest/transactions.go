package storetest

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func projectCount(t *testing.T, st store.Store) int {
	t.Helper()
	list, err := st.ListProjects(t.Context())
	noErr(t, "ListProjects", err)
	return len(list)
}

var transactionCases = []Case{
	{
		Name:   "commits-when-the-function-returns-nil",
		Covers: []string{"InTx", "CreateProject", "GetProject"},
		Run: func(t *testing.T, st store.Store) {
			var created domain.Project
			err := st.InTx(t.Context(), func(tx store.Store) error {
				created = projectValue()
				return tx.CreateProject(t.Context(), &created)
			})
			noErr(t, "InTx", err)
			got, err := st.GetProject(t.Context(), created.ID)
			noErr(t, "GetProject", err)
			sameValue(t, "project", got, created)
		},
	},
	{
		Name:   "reads-its-own-writes",
		Covers: []string{"InTx", "CreateProject", "GetProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			err := st.InTx(t.Context(), func(tx store.Store) error {
				p := projectValue()
				if err := tx.CreateProject(t.Context(), &p); err != nil {
					return err
				}
				if _, err := tx.GetProject(t.Context(), p.ID); err != nil {
					return err
				}
				list, err := tx.ListProjects(t.Context())
				if err != nil {
					return err
				}
				if len(list) != 1 {
					t.Errorf("projects seen inside the transaction = %d, want 1", len(list))
				}
				return nil
			})
			noErr(t, "InTx", err)
		},
	},
	{
		Name:   "rolls-back-and-returns-the-error",
		Covers: []string{"InTx", "CreateProject", "CreateRepository", "SetMetaIfAbsent", "GetMeta", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			key := unique("storetest.rolled-back")
			err := st.InTx(t.Context(), func(tx store.Store) error {
				p := projectValue()
				if err := tx.CreateProject(t.Context(), &p); err != nil {
					return err
				}
				r := repositoryValue(p.ID)
				if err := tx.CreateRepository(t.Context(), &r); err != nil {
					return err
				}
				if _, err := tx.SetMetaIfAbsent(t.Context(), key, "value"); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			if n := projectCount(t, st); n != 0 {
				t.Fatalf("%d projects after a rollback, want 0", n)
			}
			_, err = st.GetMeta(t.Context(), key)
			wantErr(t, "GetMeta", err, store.ErrNotFound)
		},
	},
	{
		Name:   "rolls-back-writes-made-before-a-store-error",
		Covers: []string{"InTx", "CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			existing := newProject(t, st)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				p := projectValue()
				if err := tx.CreateProject(t.Context(), &p); err != nil {
					return err
				}
				dup := projectValue()
				dup.Slug = existing.Slug
				return tx.CreateProject(t.Context(), &dup)
			})
			wantErr(t, "InTx", err, store.ErrConflict)
			if n := projectCount(t, st); n != 1 {
				t.Fatalf("%d projects after a failed transaction, want 1", n)
			}
		},
	},
	{
		Name:   "a-failed-transaction-leaves-the-store-usable",
		Covers: []string{"InTx", "CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			err := st.InTx(t.Context(), func(tx store.Store) error { return errSentinel })
			wantErr(t, "InTx", err, errSentinel)
			newProject(t, st)
			if n := projectCount(t, st); n != 1 {
				t.Fatalf("%d projects, want 1", n)
			}
		},
	},
	{
		Name:   "nested-joins-the-outer-transaction",
		Covers: []string{"InTx", "CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			err := st.InTx(t.Context(), func(outer store.Store) error {
				first := projectValue()
				if err := outer.CreateProject(t.Context(), &first); err != nil {
					return err
				}
				return outer.InTx(t.Context(), func(inner store.Store) error {
					second := projectValue()
					if err := inner.CreateProject(t.Context(), &second); err != nil {
						return err
					}
					return inner.InTx(t.Context(), func(innermost store.Store) error {
						third := projectValue()
						return innermost.CreateProject(t.Context(), &third)
					})
				})
			})
			noErr(t, "InTx", err)
			if n := projectCount(t, st); n != 3 {
				t.Fatalf("%d projects after nested transactions, want 3", n)
			}
		},
	},
	{
		Name:   "an-error-in-a-nested-call-rolls-back-the-outer-transaction",
		Covers: []string{"InTx", "CreateProject", "ListProjects"},
		Run: func(t *testing.T, st store.Store) {
			err := st.InTx(t.Context(), func(outer store.Store) error {
				before := projectValue()
				if err := outer.CreateProject(t.Context(), &before); err != nil {
					return err
				}
				return outer.InTx(t.Context(), func(inner store.Store) error {
					inside := projectValue()
					if err := inner.CreateProject(t.Context(), &inside); err != nil {
						return err
					}
					return errSentinel
				})
			})
			wantErr(t, "InTx", err, errSentinel)
			if n := projectCount(t, st); n != 0 {
				t.Fatalf("%d projects after a nested failure, want 0", n)
			}
		},
	},
	{
		Name:   "an-event-appended-in-a-failed-transaction-is-not-stored",
		Covers: []string{"InTx", "AppendEvent", "MaxEventID"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				e := eventValue(p.ID)
				if err := tx.AppendEvent(t.Context(), &e); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			max, err := st.MaxEventID(t.Context(), p.ID)
			noErr(t, "MaxEventID", err)
			if max != 0 {
				t.Fatalf("MaxEventID = %d after a rollback, want 0", max)
			}
		},
	},
	{
		Name:   "a-webhook-created-in-a-failed-transaction-is-not-stored",
		Covers: []string{"InTx", "CreateWebhook", "ListWebhooks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				w := webhookValue(p.ID)
				if err := tx.CreateWebhook(t.Context(), &w); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			got, err := st.ListWebhooks(t.Context(), p.ID, false)
			noErr(t, "ListWebhooks", err)
			if len(got) != 0 {
				t.Fatalf("%d webhooks after a rollback, want 0", len(got))
			}
		},
	},
}
