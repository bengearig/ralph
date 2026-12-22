package planfile

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// FormatVersion is the layout version this build reads and writes.
const FormatVersion = 1

const (
	formatFile = "FORMAT"

	attributesFile = ".gitattributes"
	// attributesLine stops Git converting line endings, which would change the
	// plan files' bytes.
	attributesLine = "* -text"
)

// File is one plan file: its kind, its key, its path relative to the plan
// directory (slash separated) and its bytes.
type File struct {
	Kind Kind
	Key  string
	Path string
	Data []byte
}

// NewFile encodes r as a File.
func NewFile(r Record) (File, error) {
	data, err := Encode(r)
	if err != nil {
		return File{}, err
	}
	if err := checkKey(r.Kind(), r.Key()); err != nil {
		return File{}, err
	}
	return File{Kind: r.Kind(), Key: r.Key(), Path: relPath(r.Kind(), r.Key()), Data: data}, nil
}

// DecodeFile decodes f and checks that its name is its key.
func DecodeFile(f File) (Record, error) {
	r, err := Decode(f.Kind, f.Data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.Path, err)
	}
	if r.Key() != f.Key {
		return nil, fmt.Errorf("%w: %s: the file is named %q but its key is %q", ErrInvalid, f.Path, f.Key, r.Key())
	}
	return r, nil
}

// Plan holds the files of a plan.
type Plan struct {
	Files []File
}

// Add encodes r and adds it to the plan.
func (p *Plan) Add(r Record) error {
	f, err := NewFile(r)
	if err != nil {
		return err
	}
	p.Files = append(p.Files, f)
	return nil
}

// Sort orders the files by kind order and then key.
func (p *Plan) Sort() { sortFiles(p.Files) }

func sortFiles(files []File) {
	slices.SortFunc(files, func(a, b File) int {
		return cmp.Or(cmp.Compare(a.Kind.order(), b.Kind.order()), strings.Compare(a.Key, b.Key))
	})
}

// Changes lists, by path relative to the plan directory, what WriteDir did.
type Changes struct {
	Added     []string
	Changed   []string
	Removed   []string
	Unchanged []string
}

// WriteDir makes the known kind directories of dir hold exactly files, except
// that nothing is removed from the ids directory, since a clone writes only its
// own ID file. It writes the FORMAT file and makes sure .gitattributes holds
// "* -text", appending to an existing one. A file is rewritten only when its
// bytes differ, through a temporary file and an atomic rename. Other files and
// directories are left alone. Changes lists only plan files.
func WriteDir(dir string, files []File) (Changes, error) {
	var ch Changes
	want := map[string]bool{}
	for _, f := range files {
		if err := checkKey(f.Kind, f.Key); err != nil {
			return ch, err
		}
		p := relPath(f.Kind, f.Key)
		if want[p] {
			return ch, fmt.Errorf("%w: two files for %s", ErrInvalid, p)
		}
		want[p] = true
	}
	if err := checkVersion(dir, true); err != nil {
		return ch, err
	}
	sorted := slices.Clone(files)
	sortFiles(sorted)
	if err := writeIfDiffers(filepath.Join(dir, formatFile), []byte(strconv.Itoa(FormatVersion)+"\n")); err != nil {
		return ch, err
	}
	if err := writeAttributes(filepath.Join(dir, attributesFile)); err != nil {
		return ch, err
	}
	for _, f := range sorted {
		p := relPath(f.Kind, f.Key)
		existed, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			ch.Added = append(ch.Added, p)
		case err != nil:
			return ch, err
		case bytes.Equal(existed, f.Data):
			ch.Unchanged = append(ch.Unchanged, p)
			continue
		default:
			ch.Changed = append(ch.Changed, p)
		}
		if err := writeAtomic(filepath.Join(dir, filepath.FromSlash(p)), f.Data); err != nil {
			return ch, err
		}
	}
	for _, k := range Kinds() {
		if k == KindIDs {
			continue
		}
		names, err := listMarkdown(filepath.Join(dir, k.Dir()))
		if err != nil {
			return ch, err
		}
		for _, n := range names {
			p := k.Dir() + "/" + n
			if want[p] {
				continue
			}
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
				return ch, err
			}
			ch.Removed = append(ch.Removed, p)
		}
	}
	return ch, nil
}

// ReadDir returns the .md files of the known kind directories of dir, sorted,
// without decoding them. A missing directory holds no files.
func ReadDir(dir string) ([]File, error) {
	var files []File
	for _, k := range Kinds() {
		names, err := listMarkdown(filepath.Join(dir, k.Dir()))
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			key := strings.TrimSuffix(n, ".md")
			p := k.Dir() + "/" + n
			if err := checkKey(k, key); err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
			data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
			if err != nil {
				return nil, err
			}
			files = append(files, File{Kind: k, Key: key, Path: p, Data: data})
		}
	}
	if err := checkVersion(dir, len(files) == 0); err != nil {
		return nil, err
	}
	sortFiles(files)
	return files, nil
}

// StoreIDs returns the store identifiers that have an ID file in dir. It reads
// no file and does not check the format, so a malformed plan is no error.
func StoreIDs(dir string) (map[string]bool, error) {
	names, err := listMarkdown(filepath.Join(dir, KindIDs.Dir()))
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(names))
	for _, n := range names {
		ids[strings.TrimSuffix(n, ".md")] = true
	}
	return ids, nil
}

// Exists reports whether dir holds a plan, which its FORMAT file marks.
func Exists(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, formatFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// checkVersion refuses a FORMAT file that is not valid or is newer than this
// build; a missing one is accepted only when missingOK.
func checkVersion(dir string, missingOK bool) error {
	data, err := os.ReadFile(filepath.Join(dir, formatFile))
	if errors.Is(err, fs.ErrNotExist) {
		if missingOK {
			return nil
		}
		return fmt.Errorf("%w: %s has plan files but no %s file", ErrInvalid, dir, formatFile)
	}
	if err != nil {
		return err
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || v < 1 {
		return fmt.Errorf("%w: %s file in %s does not hold a format number", ErrInvalid, formatFile, dir)
	}
	if v > FormatVersion {
		return fmt.Errorf("%w: the plan files in %s are format %d and this ralph reads format %d; upgrade ralph", ErrInvalid, dir, v, FormatVersion)
	}
	return nil
}

// listMarkdown returns the sorted names of the regular .md files in dir; a
// missing directory has none.
func listMarkdown(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// writeAttributes appends rather than replaces, since dir may be a directory
// with attributes of its own.
func writeAttributes(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for l := range strings.Lines(string(data)) {
		if strings.TrimSpace(l) == attributesLine {
			return nil
		}
	}
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		data = append(data, '\n')
	}
	return writeAtomic(path, append(data, attributesLine+"\n"...))
}

func writeIfDiffers(path string, data []byte) error {
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	return writeAtomic(path, data)
}

// writeAtomic writes data to path through a temporary file in the same
// directory, so a reader sees the old file or the new one.
func writeAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(0o644); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
