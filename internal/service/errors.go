package service

import "errors"

var (
	// ErrArchived marks a write refused because its target is archived, or sits
	// under an archived initiative.
	ErrArchived = errors.New("archived")

	// ErrNeedsForce marks a delete refused because it would remove more than
	// the target alone; the message says what force would remove.
	ErrNeedsForce = errors.New("needs force")
)

type archivedError struct{ msg string }

func (e *archivedError) Error() string        { return e.msg }
func (e *archivedError) Is(target error) bool { return target == ErrArchived }

// guardRefusal marks an error of the loop guard, keeping its message.
type guardRefusal struct{ error }

func (e guardRefusal) Unwrap() error { return e.error }
