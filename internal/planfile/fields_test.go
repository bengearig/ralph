package planfile

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFieldsNamesEachKind(t *testing.T) {
	t.Parallel()
	want := map[Kind]string{
		KindInitiative: "slug title parent_card sprint implicit created_at archived_at brief",
		KindMilestone:  "initiative repository slug title position depends_on pull_request merged_at created_at description",
		KindTask:       "milestone title status position failure_count blocked_reason created_at description acceptance_criteria",
		KindNote:       "task kind created_at text",
		KindDocument:   "initiative origin_initiative kind slug title archived_at created_at body",
		KindCard:       "card_key url parent_key",
		KindSource:     "provider namespace repository issue_number url snapshot_hash revision checked_at drift_flagged_at created_at",
		KindIDs:        "entries",
	}
	for _, r := range append(fullRecords(), emptyRecords()...) {
		t.Run(string(r.Kind()), func(t *testing.T) {
			t.Parallel()
			var names []string
			for _, f := range Fields(r) {
				names = append(names, f.Name)
			}
			if got := strings.Join(names, " "); got != want[r.Kind()] {
				t.Errorf("fields = %q, want %q", got, want[r.Kind()])
			}
		})
	}
}

func TestFieldValues(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("x", 3600)
	tests := []struct {
		name  string
		r     Record
		field string
		want  string
	}{
		{"depends_on sorted", Milestone{DependsOn: []string{idD, idC}}, "depends_on", idC + "\n" + idD},
		{"no dependencies", Milestone{DependsOn: []string{}}, "depends_on", ""},
		{"time in UTC", Task{CreatedAt: Time{time.Date(2026, 12, 21, 2, 0, 0, 500_000_000, zone)}}, "created_at", "2026-12-21T01:00:00.5Z"},
		{"zero time", Task{}, "created_at", ""},
		{"pull request", Milestone{PullRequest: PullRequest{Provider: "github", Namespace: "o", Repository: "r", Number: 7}}, "pull_request", `{"provider":"github","namespace":"o","repository":"r","number":7}`},
		{"no pull request", Milestone{}, "pull_request", ""},
		{"number", Task{Position: 3}, "position", "3"},
		{"boolean", Initiative{Implicit: true}, "implicit", "true"},
		{"body", Task{AcceptanceCriteria: "a\n## b\n"}, "acceptance_criteria", "a\n## b\n"},
		{"entries sorted", IDFile{Entries: []IDEntry{{KindTask, "T-12", idB}, {KindTask, "T-9", idA}}}, "entries", "task T-9 " + idA + "\ntask T-12 " + idB},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fields := Fields(tc.r)
			i := slices.IndexFunc(fields, func(f Field) bool { return f.Name == tc.field })
			if i < 0 || fields[i].Value != tc.want {
				t.Errorf("%s of %+v = %+v, want %q", tc.field, tc.r, fields, tc.want)
			}
		})
	}
}

func TestWithFieldsRoundTripsEachKind(t *testing.T) {
	t.Parallel()
	empty := map[Kind]Record{}
	for _, r := range emptyRecords() {
		empty[r.Kind()] = r
	}
	for name, recs := range map[string][]Record{"full": fullRecords(), "empty": emptyRecords()} {
		for _, r := range recs {
			t.Run(name+"/"+string(r.Kind()), func(t *testing.T) {
				t.Parallel()
				got, err := WithFields(r, Fields(r))
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, r) {
					t.Errorf("onto itself:\n got %#v\nwant %#v", got, r)
				}
				// Every field replaced on a record that holds only the key.
				got, err = WithFields(empty[r.Kind()], Fields(r))
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(Fields(got), Fields(r)) {
					t.Errorf("onto an empty record:\n got %#v\nwant %#v", got, r)
				}
				if got.Key() != empty[r.Kind()].Key() {
					t.Errorf("key = %q, want that of the base", got.Key())
				}
			})
		}
	}
}

func TestWithFieldsReplacesOnlyNamedFields(t *testing.T) {
	t.Parallel()
	base := fullRecords()[1].(Milestone)
	got, err := WithFields(base, []Field{{"title", "New"}, {"depends_on", ""}, {"pull_request", ""}, {"merged_at", ""}})
	if err != nil {
		t.Fatal(err)
	}
	want := base
	want.Title, want.DependsOn, want.PullRequest, want.MergedAt = "New", nil, PullRequest{}, Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v", got, want)
	}
	if !reflect.DeepEqual(base, fullRecords()[1]) {
		t.Errorf("the base was changed: %#v", base)
	}
}

func TestWithFieldsRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		base  Record
		field Field
	}{
		{"unknown field", Task{}, Field{"nope", ""}},
		{"stable ID", Task{}, Field{"stable_id", idA}},
		{"card key part", Card{}, Field{"owner", idA}},
		{"source key", Source{}, Field{"initiative", idA}},
		{"ID file key", IDFile{}, Field{"store", "x"}},
		{"bad time", Task{}, Field{"created_at", "yesterday"}},
		{"bad number", Task{}, Field{"position", "one"}},
		{"bad boolean", Initiative{}, Field{"implicit", "maybe"}},
		{"bad pull request", Milestone{}, Field{"pull_request", "#7"}},
		{"bad entry", IDFile{}, Field{"entries", "task T-1"}},
		{"pointer", &Task{}, Field{"title", "x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, err := WithFields(tc.base, []Field{tc.field}); !errors.Is(err, ErrInvalid) {
				t.Errorf("WithFields = %#v, %v; want ErrInvalid", got, err)
			}
		})
	}
}
