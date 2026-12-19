package domain

import (
	"fmt"
	"strconv"
	"strings"
)

// Kind is a kind of entity that has a display ID.
type Kind string

// The kinds of entity.
const (
	KindInitiative Kind = "initiative"
	KindMilestone  Kind = "milestone"
	KindTask       Kind = "task"
	KindDocument   Kind = "document"
	KindNote       Kind = "note"
	KindProject    Kind = "project"
	KindRepository Kind = "repository"
)

// Prefix returns the display ID prefix of k, or "?" for an unknown kind.
func (k Kind) Prefix() string {
	switch k {
	case KindInitiative:
		return "I"
	case KindMilestone:
		return "M"
	case KindTask:
		return "T"
	case KindDocument:
		return "D"
	case KindNote:
		return "N"
	case KindProject:
		return "P"
	case KindRepository:
		return "R"
	}
	return "?"
}

// Kinds returns the searchable kinds in display order.
func Kinds() []Kind {
	return []Kind{KindInitiative, KindMilestone, KindTask, KindDocument}
}

// ParseKind parses a kind name, ignoring case and surrounding spaces.
func ParseKind(s string) (Kind, error) {
	k := Kind(strings.ToLower(strings.TrimSpace(s)))
	switch k {
	case KindInitiative, KindMilestone, KindTask, KindDocument, KindNote:
		return k, nil
	}
	return "", fmt.Errorf("%w: unknown kind %q (want initiative, milestone, task, document or note)", ErrInvalid, s)
}

// FormatID returns the display ID of id, for example "M-3".
func FormatID(k Kind, id int64) string {
	return k.Prefix() + "-" + strconv.FormatInt(id, 10)
}

// ParseID parses a display ID of kind k, such as "T-12", or a bare number.
func ParseID(k Kind, s string) (int64, error) {
	bad := func() (int64, error) {
		return 0, fmt.Errorf("%w: %q is not a %s ID (want %s-<number> or a number of 1 or more)",
			ErrInvalid, s, k, k.Prefix())
	}
	num := strings.TrimSpace(s)
	if prefix, rest, ok := strings.Cut(num, "-"); ok {
		if !strings.EqualFold(prefix, k.Prefix()) {
			return bad()
		}
		num = rest
	}
	if num == "" {
		return bad()
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return bad()
		}
	}
	id, err := strconv.ParseInt(num, 10, 64)
	if err != nil || id < 1 {
		return bad()
	}
	return id, nil
}
