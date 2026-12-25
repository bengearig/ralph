package planfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// countersDir holds the export counter of each store, in a file named by the
// store identifier. It is not a Kind, so WriteDir leaves it alone.
const countersDir = "counters"

// ReadCounters returns the export counter of every store that has one in dir. A
// missing directory holds none.
func ReadCounters(dir string) (map[string]int64, error) {
	entries, err := os.ReadDir(filepath.Join(dir, countersDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	counters := map[string]int64{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !e.Type().IsRegular() {
			continue
		}
		p := countersDir + "/" + name
		if !safeName(name) {
			return nil, fmt.Errorf("%w: %s: %q is not a usable store identifier", ErrInvalid, p, name)
		}
		data, err := os.ReadFile(filepath.Join(dir, countersDir, name))
		if err != nil {
			return nil, err
		}
		// 62 bits leave room to count on from whatever is read.
		n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 62)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%w: %s does not hold a number of at least 1; "+
				"if git left a conflict in it, keep the larger number", ErrInvalid, p)
		}
		counters[name] = int64(n)
	}
	return counters, nil
}

// WriteCounter sets the export counter of the store in dir.
func WriteCounter(dir, storeID string, n int64) error {
	if !safeName(storeID) || n < 1 {
		return fmt.Errorf("%w: cannot write the counter %d of store %q", ErrInvalid, n, storeID)
	}
	return writeAtomic(filepath.Join(dir, countersDir, storeID), []byte(strconv.FormatInt(n, 10)+"\n"))
}
