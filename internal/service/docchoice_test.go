package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestParseDocumentChoice(t *testing.T) {
	t.Parallel()
	valid := []struct {
		name  string
		items []string
		want  DocumentChoice
	}{
		{"all", []string{"all"}, DocumentChoice{All: true}},
		{"upper all", []string{"ALL"}, DocumentChoice{All: true}},
		{"padded none", []string{" none "}, DocumentChoice{None: true}},
		{"one id", []string{"D-1"}, DocumentChoice{IDs: []int64{1}}},
		{"lower id", []string{"d-2"}, DocumentChoice{IDs: []int64{2}}},
		{"two ids", []string{"D-1", "D-2"}, DocumentChoice{IDs: []int64{1, 2}}},
		{"empty", []string{}, DocumentChoice{}},
		{"nil", nil, DocumentChoice{}},
	}
	for _, tc := range valid {
		got, err := ParseDocumentChoice(tc.items)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
	if (DocumentChoice{}).chosen() {
		t.Error("zero choice reports chosen")
	}
	invalid := [][]string{{"all", "D-1"}, {"all", "none"}, {"none", "none"}, {"I-1"}, {"x"}}
	for _, items := range invalid {
		if _, err := ParseDocumentChoice(items); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%q: err = %v, want ErrInvalid", items, err)
		}
	}
}

func TestDocumentChoiceError(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	init1 := newInitiative(t, svc, "One")
	design := newDocument(t, svc, DocumentInput{InitiativeID: init1, Kind: domain.DocDesign, Title: "Shape"})
	decision := newDocument(t, svc, DocumentInput{InitiativeID: init1, Kind: domain.DocDecision, Title: "Choice"})
	brief := newDocument(t, svc, DocumentInput{InitiativeID: init1, Kind: domain.DocBrief, Title: "Brief"})

	_, err := svc.ArchiveInitiative(t.Context(), init1, DocumentChoice{})
	if !errors.Is(err, ErrDocumentChoiceRequired) {
		t.Fatalf("err = %v, want ErrDocumentChoiceRequired", err)
	}
	var ce *DocumentChoiceError
	if !errors.As(err, &ce) {
		t.Fatalf("err %T is not *DocumentChoiceError", err)
	}
	if errors.Unwrap(err) != nil {
		t.Error("DocumentChoiceError wraps another error")
	}
	if got, want := ce.SuggestedIDs(), design.ID+","+decision.ID; got != want {
		t.Errorf("SuggestedIDs = %q, want %q", got, want)
	}
	msg := err.Error()
	for _, d := range []DocumentView{design, decision, brief} {
		if !strings.Contains(msg, "  "+d.ID+"  "+d.Kind+"  \""+d.Title+"\"") {
			t.Errorf("message lacks line for %s:\n%s", d.ID, msg)
		}
	}
	if !strings.Contains(msg, "Suggested (design and decision documents): "+design.ID+", "+decision.ID) {
		t.Errorf("message lacks suggestion:\n%s", msg)
	}

	init2 := newInitiative(t, svc, "Two")
	newDocument(t, svc, DocumentInput{InitiativeID: init2, Kind: domain.DocBrief, Title: "Only"})
	_, err = svc.ArchiveInitiative(t.Context(), init2, DocumentChoice{})
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v", err)
	}
	if ce.SuggestedIDs() != "" || !strings.Contains(err.Error(), "Suggested: none") {
		t.Errorf("no-suggestion case: ids %q, message:\n%s", ce.SuggestedIDs(), err)
	}
}
