package event

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

func TestTypesAreValidAndUnique(t *testing.T) {
	t.Parallel()
	seen := map[Type]bool{}
	for _, ty := range Types() {
		if seen[ty] {
			t.Errorf("duplicate type %q", ty)
		}
		seen[ty] = true
		if !ty.Valid() {
			t.Errorf("%q is not valid", ty)
		}
	}
	if Type("task.exploded").Valid() {
		t.Error("a made-up type is valid")
	}
	got := Types()
	got[0] = "x"
	if Types()[0] == "x" {
		t.Error("Types returns shared storage")
	}
}

func TestTypeNamesAndKinds(t *testing.T) {
	t.Parallel()
	for _, ty := range Types() {
		prefix, verb, ok := strings.Cut(string(ty), ".")
		if !ok || verb == "" {
			t.Errorf("%q is not <kind>.<verb>", ty)
			continue
		}
		want := domain.Kind(prefix)
		if prefix == "pull_request" {
			want = domain.KindMilestone
		}
		if got := ty.Kind(); got != want {
			t.Errorf("%q Kind = %q, want %q", ty, got, want)
		}
	}
	if MilestoneMerged.Kind() != domain.KindMilestone || !MilestoneMerged.Valid() || Version(MilestoneMerged) != 1 {
		t.Error("milestone.merged is not a version 1 milestone event")
	}
	if PullRequestRecorded.Kind() != domain.KindMilestone || PullRequestCleared.Kind() != domain.KindMilestone {
		t.Error("pull request types are not about milestones")
	}
}

func TestEveryTypeHasAVersion(t *testing.T) {
	t.Parallel()
	for _, ty := range Types() {
		if Version(ty) < 1 {
			t.Errorf("Version(%q) = %d", ty, Version(ty))
		}
	}
	if got := Version("nope.nothing"); got != 0 {
		t.Errorf("Version of an invalid type = %d, want 0", got)
	}
}

func TestMatches(t *testing.T) {
	t.Parallel()
	for _, ty := range Types() {
		if !Matches(nil, ty) || !Matches([]Type{}, ty) {
			t.Errorf("an empty filter does not match %q", ty)
		}
	}
	filter := []Type{TaskCreated, TaskDeleted}
	for _, ty := range Types() {
		want := ty == TaskCreated || ty == TaskDeleted
		if got := Matches(filter, ty); got != want {
			t.Errorf("Matches(%q) = %v, want %v", ty, got, want)
		}
	}
}

func TestPayloadRoundTrip(t *testing.T) {
	t.Parallel()
	resource := map[string]any{"id": 7, "title": "New"}
	raw, err := EncodePayload(resource, Change{From: "TODO", To: "DONE", PreviousTitle: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePayload(Version(TaskStatusChanged), raw)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":7,"title":"New"}`; string(p.Resource) != want {
		t.Errorf("Resource = %s, want %s", p.Resource, want)
	}
	if p.From != "TODO" || p.To != "DONE" || p.PreviousTitle != "Old" {
		t.Errorf("payload = %+v", p)
	}

	empty, err := EncodePayload(resource, Change{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"from", "to", "previous_title"} {
		if strings.Contains(string(empty), key) {
			t.Errorf("empty change left %q in %s", key, empty)
		}
	}
}

func TestEncodePayloadRefusesUnmarshalableResource(t *testing.T) {
	t.Parallel()
	if _, err := EncodePayload(make(chan int), Change{}); err == nil {
		t.Error("expected an error")
	}
}

func TestDecodeRefusesUnknownVersion(t *testing.T) {
	t.Parallel()
	for _, v := range []int{0, 99} {
		if _, err := DecodePayload(v, json.RawMessage(`{}`)); !errors.Is(err, ErrUnknownVersion) {
			t.Errorf("version %d: err = %v, want ErrUnknownVersion", v, err)
		}
	}
}

func TestDecodeRefusesBadJSON(t *testing.T) {
	t.Parallel()
	_, err := DecodePayload(1, json.RawMessage(`{`))
	if err == nil || errors.Is(err, ErrUnknownVersion) {
		t.Errorf("err = %v, want a JSON error", err)
	}
}

func TestEventJSONNames(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(Event{
		ID: 1, ProjectID: 2, Type: TaskCreated, Version: 1, Kind: domain.KindTask,
		ResourceID: 3, Payload: json.RawMessage(`{}`), CreatedAt: time.Unix(0, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "project_id", "type", "version", "kind", "resource_id", "payload", "created_at"} {
		if _, ok := m[key]; !ok {
			t.Errorf("missing key %q in %s", key, raw)
		}
	}
	if len(m) != 8 {
		t.Errorf("keys = %v", m)
	}
	if _, ok := m["id"].(float64); !ok {
		t.Errorf("id is %T, want a number", m["id"])
	}
}

func TestSourceTypesAreInitiativeEvents(t *testing.T) {
	t.Parallel()
	for _, ty := range []Type{InitiativeSourceLinked, InitiativeSourceUpdated} {
		if !ty.Valid() || ty.Kind() != domain.KindInitiative || Version(ty) != 1 {
			t.Errorf("%q: valid %t, kind %q, version %d", ty, ty.Valid(), ty.Kind(), Version(ty))
		}
		if !slices.Contains(Types(), ty) {
			t.Errorf("Types lacks %q", ty)
		}
	}
}
