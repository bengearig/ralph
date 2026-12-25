package plansync

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

func TestExportRebuildExportIsStable(t *testing.T) {
	t.Parallel()
	f, dir := exported(t)
	g := newTarget(t)
	// YAML must quote it, and no generated identifier can equal it.
	const own = "100"
	must(g.st.SetMetaIfAbsent(t.Context(), store.StoreIDMetaKey, own))
	g.mustRebuild(t, dir)

	// Force, since the base the rebuild saved makes an empty directory look like removed files.
	again := filepath.Join(t.TempDir(), "plan")
	must(Export(t.Context(), g.st, g.projectID, again, ExportOptions{Force: true}))

	want, got := snapshot(t, dir), snapshot(t, again)
	sourceIDs := "ids/" + f.storeID + ".md"
	ids := must(planfile.Decode(planfile.KindIDs, []byte(want[sourceIDs]))).(planfile.IDFile)
	ids.Store = own
	want["ids/"+own+".md"] = string(must(planfile.Encode(ids)))
	delete(want, sourceIDs)
	want["counters/"+own] = want["counters/"+f.storeID]
	delete(want, "counters/"+f.storeID)
	for path, data := range want {
		if got[path] != data {
			t.Errorf("%s:\n%q\nwant\n%q", path, got[path], data)
		}
	}
	for path := range got {
		if _, found := want[path]; !found {
			t.Errorf("extra file %s", path)
		}
	}
}

// planText is the free text of one resource of each kind, as stored.
type planText struct {
	initiativeTitle, brief, parentCard, sprint       string
	milestoneTitle, milestoneDescription             string
	taskTitle, description, criteria, blockedReason  string
	note, documentTitle, documentBody, oneOffTitle   string
	oneOffDescription, oneOffCriteria, oneOffBlocked string
}

func (f *fixture) setText(t *testing.T, s string) {
	t.Helper()
	ctx := t.Context()
	titled := strings.TrimSpace(s) != ""

	i := must(f.st.GetInitiative(ctx, f.initiative))
	i.Brief, i.ParentCard, i.Sprint = s, s, s
	if titled {
		i.Title = s
	}
	ok(t, f.st.UpdateInitiative(ctx, &i))

	m := must(f.st.GetMilestone(ctx, f.first))
	m.Description = s
	if titled {
		m.Title = s
	}
	ok(t, f.st.UpdateMilestone(ctx, &m))

	for _, id := range []int64{f.taskA, f.oneOff} {
		task := must(f.st.GetTask(ctx, id))
		task.Description, task.AcceptanceCriteria, task.BlockedReason = s, s, s
		if titled {
			task.Title, task.Status = s, domain.StatusBlocked
		}
		ok(t, f.st.UpdateTask(ctx, &task))
	}

	if titled {
		n := domain.TaskNote{TaskID: f.taskC, Kind: domain.NoteGeneral, Body: s}
		ok(t, f.st.AddTaskNote(ctx, &n))
		f.note = n.ID
	}

	d := must(f.st.GetDocument(ctx, f.initDoc))
	d.Body = s
	if titled {
		d.Title = s
	}
	ok(t, f.st.UpdateDocument(ctx, &d))
}

func textOf(t *testing.T, st store.Store, f *fixture) planText {
	t.Helper()
	ctx := t.Context()
	i := must(st.GetInitiative(ctx, f.initiative))
	m := must(st.GetMilestone(ctx, f.first))
	a := must(st.GetTask(ctx, f.taskA))
	o := must(st.GetTask(ctx, f.oneOff))
	d := must(st.GetDocument(ctx, f.initDoc))
	return planText{
		initiativeTitle: i.Title, brief: i.Brief, parentCard: i.ParentCard, sprint: i.Sprint,
		milestoneTitle: m.Title, milestoneDescription: m.Description,
		taskTitle: a.Title, description: a.Description, criteria: a.AcceptanceCriteria, blockedReason: a.BlockedReason,
		note: must(st.GetTaskNote(ctx, f.note)).Body, documentTitle: d.Title, documentBody: d.Body,
		oneOffTitle: o.Title, oneOffDescription: o.Description, oneOffCriteria: o.AcceptanceCriteria, oneOffBlocked: o.BlockedReason,
	}
}

func TestAwkwardText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, text string }{
		{"empty", ""},
		{"only spaces", "   "},
		{"only newlines", "\n\n\n"},
		{"delimiter", "---"},
		{"delimiter between lines", "before\n---\nafter"},
		{"front matter lookalike", "---\nstable_id: x\n---\n"},
		{"document end marker", "...\n..."},
		{"mapping", "key: value"},
		{"sequence", "- item\n- other"},
		{"comment", "# not a comment # either"},
		{"flow collections", "[a, b] {c: d}"},
		{"quotes", `"double" 'single' \ backslash`},
		{"indicators", "&anchor *alias !tag %dir @at `tick` | > ?"},
		{"boolean", "true"},
		{"null", "null"},
		{"tilde", "~"},
		{"number", "0123"},
		{"timestamp", "2026-12-21T00:00:00Z"},
		{"merge key", "<<"},
		{"trailing spaces", "trailing   "},
		{"trailing spaces on lines", "line   \nnext  \n   "},
		{"leading spaces", "   lead"},
		{"indented first line", "  indented first\nsecond"},
		{"leading newline then indent", "\n  indented after a blank line"},
		{"tabs", "\tindented\n\t\tmore\t"},
		{"leading dash", "-x"},
		{"leading dashes", "-- option"},
		{"unicode", "héllo 世界 🎉 e\u0301 \u200b"},
		{"unicode line breaks", "a\u2028b\u2029c\u0085d"},
		{"byte order mark", "\ufeffmarked"},
		{"carriage returns", "a\r\nb\r"},
		{"control characters", "bell\a escape\x1b nul\x00 end"},
		{"trailing newlines", "ends\n\n\n"},
		{"leading newlines", "\n\nstarts"},
		{"very long line", strings.Repeat("word ", 5000) + "end"},
		{"very long word", strings.Repeat("x", 100_000)},
		{"description heading", "## Description"},
		{"criteria heading", "## Acceptance criteria"},
		{"headings between text", "x\n\n## Acceptance criteria\n\ny\n\n## Description\n\nz"},
		{"escaped headings", "\\## Description\n\\\\## Acceptance criteria\n## Description"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.setText(t, tc.text)
			want := textOf(t, f.st, f)
			if want.brief != tc.text || want.description != tc.text {
				t.Fatalf("the source store does not hold the text: %q, %q", want.brief, want.description)
			}
			dir := filepath.Join(t.TempDir(), "plan")
			f.export(t, dir, ExportOptions{})

			g := newTarget(t)
			g.mustRebuild(t, dir)
			if got := textOf(t, g.st, f); got != want {
				t.Errorf("after the rebuild:\n%+q\nwant\n%+q", got, want)
			}
			if !mapsEqual(resources(f.collect(t)), resources(must(Collect(t.Context(), g.st, g.projectID)))) {
				t.Error("the resource files differ")
			}
		})
	}
}
