package planfile

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/bengearig/ralph/internal/domain"
)

// Time is a timestamp written as RFC 3339 in UTC, and as an empty string when zero.
type Time struct{ time.Time }

// MarshalYAML implements yaml.Marshaler.
func (t Time) MarshalYAML() (any, error) {
	return t.text(), nil
}

func (t Time) text() string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (t *Time) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := parseTime(s)
	if err != nil {
		return err
	}
	*t = v
	return nil
}

func parseTime(s string) (Time, error) {
	if s == "" {
		return Time{}, nil
	}
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return Time{}, fmt.Errorf("%q is not an RFC 3339 time", s)
	}
	return Time{v.UTC()}, nil
}

// Initiative is an initiative file; the brief is its body.
type Initiative struct {
	StableID   string `yaml:"stable_id" plan:"key"`
	Slug       string `yaml:"slug"`
	Title      string `yaml:"title"`
	ParentCard string `yaml:"parent_card"`
	Sprint     string `yaml:"sprint"`
	Implicit   bool   `yaml:"implicit"`
	CreatedAt  Time   `yaml:"created_at"`
	ArchivedAt Time   `yaml:"archived_at"`
	Brief      string `yaml:"-" plan:"brief"`
}

// PullRequest identifies the pull request of a milestone.
type PullRequest struct {
	Provider   string `yaml:"provider" json:"provider"`
	Namespace  string `yaml:"namespace" json:"namespace"`
	Repository string `yaml:"repository" json:"repository"`
	Number     int    `yaml:"number" json:"number"`
}

// Milestone is a milestone file; the description is its body.
type Milestone struct {
	StableID    string      `yaml:"stable_id" plan:"key"`
	Initiative  string      `yaml:"initiative"`
	Repository  string      `yaml:"repository"`
	Slug        string      `yaml:"slug"`
	Title       string      `yaml:"title"`
	Position    int         `yaml:"position"`
	DependsOn   []string    `yaml:"depends_on"`
	PullRequest PullRequest `yaml:"pull_request"`
	MergedAt    Time        `yaml:"merged_at"`
	CreatedAt   Time        `yaml:"created_at"`
	Description string      `yaml:"-" plan:"description"`
}

// Task is a task file; the description and the acceptance criteria are its body.
type Task struct {
	StableID           string        `yaml:"stable_id" plan:"key"`
	Milestone          string        `yaml:"milestone"`
	Title              string        `yaml:"title"`
	Status             domain.Status `yaml:"status"`
	Position           int           `yaml:"position"`
	FailureCount       int           `yaml:"failure_count"`
	BlockedReason      string        `yaml:"blocked_reason"`
	CreatedAt          Time          `yaml:"created_at"`
	Description        string        `yaml:"-" plan:"description"`
	AcceptanceCriteria string        `yaml:"-" plan:"acceptance_criteria"`
}

// Note is a task note file; the text is its body.
type Note struct {
	StableID  string          `yaml:"stable_id" plan:"key"`
	Task      string          `yaml:"task"`
	NoteKind  domain.NoteKind `yaml:"kind"`
	CreatedAt Time            `yaml:"created_at"`
	Text      string          `yaml:"-" plan:"text"`
}

// Document is a document file; the document's body is its body.
type Document struct {
	StableID         string         `yaml:"stable_id" plan:"key"`
	Initiative       string         `yaml:"initiative"`
	OriginInitiative string         `yaml:"origin_initiative"`
	DocKind          domain.DocKind `yaml:"kind"`
	Slug             string         `yaml:"slug"`
	Title            string         `yaml:"title"`
	ArchivedAt       Time           `yaml:"archived_at"`
	CreatedAt        Time           `yaml:"created_at"`
	Body             string         `yaml:"-" plan:"body"`
}

// Card is the record of a card in a task manager; it has no body.
type Card struct {
	CardKind  string `yaml:"kind" plan:"key"`
	Owner     string `yaml:"owner" plan:"key"`
	Provider  string `yaml:"provider" plan:"key"`
	CardKey   string `yaml:"card_key"`
	URL       string `yaml:"url"`
	ParentKey string `yaml:"parent_key"`
}

// Source links an initiative to its issue; it has no body.
type Source struct {
	Initiative     string `yaml:"initiative" plan:"key"`
	Provider       string `yaml:"provider"`
	Namespace      string `yaml:"namespace"`
	Repository     string `yaml:"repository"`
	IssueNumber    int    `yaml:"issue_number"`
	URL            string `yaml:"url"`
	SnapshotHash   string `yaml:"snapshot_hash"`
	Revision       string `yaml:"revision"`
	CheckedAt      Time   `yaml:"checked_at"`
	DriftFlaggedAt Time   `yaml:"drift_flagged_at"`
	CreatedAt      Time   `yaml:"created_at"`
}

// IDEntry maps a display ID to a stable ID.
type IDEntry struct {
	Kind     Kind   `yaml:"kind"`
	Display  string `yaml:"display"`
	StableID string `yaml:"stable_id"`
}

// IDFile is a clone's file of the display IDs it uses; it has no body.
type IDFile struct {
	Store   string    `yaml:"store" plan:"key"`
	Entries []IDEntry `yaml:"entries"`
}

func (Initiative) Kind() Kind { return KindInitiative }
func (Milestone) Kind() Kind  { return KindMilestone }
func (Task) Kind() Kind       { return KindTask }
func (Note) Kind() Kind       { return KindNote }
func (Document) Kind() Kind   { return KindDocument }
func (Card) Kind() Kind       { return KindCard }
func (Source) Kind() Kind     { return KindSource }
func (IDFile) Kind() Kind     { return KindIDs }

func (r Initiative) Key() string { return r.StableID }
func (r Milestone) Key() string  { return r.StableID }
func (r Task) Key() string       { return r.StableID }
func (r Note) Key() string       { return r.StableID }
func (r Document) Key() string   { return r.StableID }
func (r Card) Key() string       { return r.CardKind + "-" + r.Owner + "-" + r.Provider }
func (r Source) Key() string     { return r.Initiative }
func (r IDFile) Key() string     { return r.Store }

func (r Initiative) Path(dir string) string { return recordPath(dir, r) }
func (r Milestone) Path(dir string) string  { return recordPath(dir, r) }
func (r Task) Path(dir string) string       { return recordPath(dir, r) }
func (r Note) Path(dir string) string       { return recordPath(dir, r) }
func (r Document) Path(dir string) string   { return recordPath(dir, r) }
func (r Card) Path(dir string) string       { return recordPath(dir, r) }
func (r Source) Path(dir string) string     { return recordPath(dir, r) }
func (r IDFile) Path(dir string) string     { return recordPath(dir, r) }

func (r Initiative) validate() error { return checkStableID("stable_id", r.StableID, false) }

func (r Milestone) validate() error {
	if err := checkStableID("stable_id", r.StableID, false); err != nil {
		return err
	}
	if err := checkStableID("initiative", r.Initiative, false); err != nil {
		return err
	}
	for _, d := range r.DependsOn {
		if err := checkStableID("depends_on", d, false); err != nil {
			return err
		}
	}
	return nil
}

func (r Task) validate() error {
	if err := checkStableID("stable_id", r.StableID, false); err != nil {
		return err
	}
	if err := checkStableID("milestone", r.Milestone, false); err != nil {
		return err
	}
	if !r.Status.Valid() {
		return fieldErr("status", "unknown status %q", r.Status)
	}
	return nil
}

func (r Note) validate() error {
	if err := checkStableID("stable_id", r.StableID, false); err != nil {
		return err
	}
	if err := checkStableID("task", r.Task, false); err != nil {
		return err
	}
	if !slices.Contains([]domain.NoteKind{domain.NoteGeneral, domain.NoteKickback, domain.NoteIteration}, r.NoteKind) {
		return fieldErr("kind", "unknown note kind %q", r.NoteKind)
	}
	return nil
}

func (r Document) validate() error {
	if err := checkStableID("stable_id", r.StableID, false); err != nil {
		return err
	}
	if err := checkStableID("initiative", r.Initiative, true); err != nil {
		return err
	}
	if err := checkStableID("origin_initiative", r.OriginInitiative, true); err != nil {
		return err
	}
	if !slices.Contains(domain.DocKinds(), r.DocKind) {
		return fieldErr("kind", "unknown document kind %q", r.DocKind)
	}
	return nil
}

func (r Card) validate() error {
	if !slices.Contains([]string{"initiative", "milestone", "task"}, r.CardKind) {
		return fieldErr("kind", "unknown card kind %q", r.CardKind)
	}
	if err := checkStableID("owner", r.Owner, false); err != nil {
		return err
	}
	if !safeName(r.Provider) {
		return fieldErr("provider", "%q is not usable in a file name", r.Provider)
	}
	return nil
}

func (r Source) validate() error { return checkStableID("initiative", r.Initiative, false) }

var displayRE = regexp.MustCompile(`^[A-Z]+-[0-9]+$`)

func (r IDFile) validate() error {
	if !safeName(r.Store) {
		return fieldErr("store", "%q is not usable in a file name", r.Store)
	}
	for _, e := range r.Entries {
		if !slices.Contains([]Kind{KindInitiative, KindMilestone, KindTask, KindNote, KindDocument}, e.Kind) {
			return fieldErr("entries.kind", "unknown kind %q", e.Kind)
		}
		if !displayRE.MatchString(e.Display) {
			return fieldErr("entries.display", "%q is not a display ID", e.Display)
		}
		if err := checkStableID("entries.stable_id", e.StableID, false); err != nil {
			return err
		}
	}
	return nil
}

func displayNumber(d string) int {
	n, _ := strconv.Atoi(d[strings.LastIndexByte(d, '-')+1:])
	return n
}

func sortedEntries(in []IDEntry) []IDEntry {
	out := slices.Clone(in)
	slices.SortStableFunc(out, func(a, b IDEntry) int {
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		if c := displayNumber(a.Display) - displayNumber(b.Display); c != 0 {
			return c
		}
		return strings.Compare(a.Display, b.Display)
	})
	return out
}
