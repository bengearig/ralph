package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

// Outcomes of an --as-new import.
const (
	AsNewCreated = "created"
	AsNewSkipped = "skipped"
	AsNewRefused = "refused"
	AsNewFailed  = "failed"
)

// AsNewReasonImported is the reason for skipping an unchanged, already imported file.
const AsNewReasonImported = "already imported"

// AsNewChangedHint explains a refusal for a file that changed since its import.
const AsNewChangedHint = "changed since its last import; use /" + names.CommandNamespace + ":import to integrate it, or --again to create a new document"

// AsNewOptions scope and shape the documents ImportAsNew creates.
type AsNewOptions struct {
	Kind domain.DocKind
	// InitiativeID zero means project-wide documents.
	InitiativeID int64
	// Again creates a new document even for files that were already imported.
	Again bool
	// Progress, if set, is called as described on ImportProgress, after every
	// file including skipped, refused and failed ones.
	Progress ImportProgress
}

// AsNewOutcome says what ImportAsNew did for one path.
type AsNewOutcome struct {
	Path     string `json:"path"`
	Outcome  string `json:"outcome"`
	Document string `json:"document,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// Err is the error behind AsNewFailed, for a caller that must not show it.
	Err error `json:"-"`
}

// ImportAsNew imports each file verbatim as one new document and records it
// done. Each file is its own transaction; a per-file error is reported as a
// failed outcome and the other files continue.
func (s *Service) ImportAsNew(ctx context.Context, files []ImportFile, opts AsNewOptions) ([]AsNewOutcome, error) {
	if _, err := domain.ParseDocKind(string(opts.Kind)); err != nil {
		return nil, err
	}
	for _, f := range files {
		if err := domain.ValidateImportPath(f.Path); err != nil {
			return nil, err
		}
	}
	// Each file's error is only an outcome, so refuse before the first.
	if err := s.CheckProjectWritable(ctx); err != nil {
		return nil, err
	}
	if opts.InitiativeID != 0 {
		err := s.CheckInitiativeWritable(ctx, opts.InitiativeID)
		if err != nil {
			return nil, fmt.Errorf("--as-new initiative %s: %w", domain.FormatID(domain.KindInitiative, opts.InitiativeID), err)
		}
	}
	if opts.Progress != nil {
		opts.Progress(0, len(files), "")
	}
	out := make([]AsNewOutcome, 0, len(files))
	for i, f := range files {
		var o AsNewOutcome
		err := s.InTx(ctx, func(tx *Service) error {
			var err error
			o, err = tx.importAsNew(ctx, f, opts)
			return err
		})
		if err != nil {
			o = AsNewOutcome{Path: f.Path, Outcome: AsNewFailed, Reason: err.Error(), Err: err}
		}
		out = append(out, o)
		if opts.Progress != nil {
			opts.Progress(i+1, len(files), f.Path)
		}
	}
	return out, nil
}

func (s *Service) importAsNew(ctx context.Context, f ImportFile, opts AsNewOptions) (AsNewOutcome, error) {
	hash := hashContent(f.Content)
	im, err := s.store.GetImportByPath(ctx, s.projectID, f.Path)
	exists := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return AsNewOutcome{}, err
	}
	if exists && im.Status == domain.ImportDone && !opts.Again {
		if im.ContentHash == hash {
			return AsNewOutcome{Path: f.Path, Outcome: AsNewSkipped, Reason: AsNewReasonImported}, nil
		}
		return AsNewOutcome{Path: f.Path, Outcome: AsNewRefused, Reason: AsNewChangedHint}, nil
	}
	doc, err := s.CreateDocument(ctx, DocumentInput{
		InitiativeID: opts.InitiativeID,
		Kind:         opts.Kind,
		Title:        importTitle(f),
		Body:         f.Content,
	})
	if err != nil {
		return AsNewOutcome{}, err
	}
	docID, err := domain.ParseID(domain.KindDocument, doc.ID)
	if err != nil {
		return AsNewOutcome{}, err
	}
	now := time.Now().UTC()
	im.ProjectID, im.Path = s.projectID, f.Path
	im.Content, im.ContentHash, im.Size = f.Content, hash, int64(len(f.Content))
	im.Status, im.Note = domain.ImportDone, ""
	im.LastDoneHash, im.ProcessedAt = hash, now
	if exists {
		err = s.store.UpdateImport(ctx, &im)
	} else {
		im.QueuedAt = now
		err = s.store.CreateImport(ctx, &im)
	}
	if err != nil {
		return AsNewOutcome{}, err
	}
	if err := s.store.AddImportLink(ctx, im.ID, docID, domain.ImportCreated); err != nil {
		return AsNewOutcome{}, err
	}
	return AsNewOutcome{Path: f.Path, Outcome: AsNewCreated, Document: doc.ID}, nil
}

// importTitle is the first level-one heading outside fenced code blocks, else
// the file's base name without its extension.
func importTitle(f ImportFile) string {
	var fence string
	for _, line := range strings.Split(f.Content, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) <= 3 {
			if fence != "" {
				if closesFence(trimmed, fence) {
					fence = ""
				}
				continue
			}
			if m := openingFence(trimmed); m != "" {
				fence = m
				continue
			}
		}
		if fence != "" {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "#"); ok && len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
			if t := strings.TrimSpace(rest); t != "" {
				return t
			}
		}
	}
	base := path.Base(f.Path)
	return strings.TrimSuffix(base, path.Ext(base))
}

// openingFence returns the run of fence characters that opens a fence on the
// line, or "" when the line opens none.
func openingFence(trimmed string) string {
	for _, c := range []string{"`", "~"} {
		n := len(trimmed) - len(strings.TrimLeft(trimmed, c))
		if n >= 3 {
			return strings.Repeat(c, n)
		}
	}
	return ""
}

// closesFence reports whether the line is a run of at least as many of the
// opening marker's character as the opener had, and nothing else.
func closesFence(trimmed, fence string) bool {
	run := strings.TrimRight(trimmed, " \t")
	return len(run) >= len(fence) && strings.Trim(run, fence[:1]) == ""
}
