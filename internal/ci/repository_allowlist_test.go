package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ciPkg = "github.com/bengearig/ralph/internal/ci"

func packagingTimes() []string {
	return []string{
		ciPkg + " TestPackageWindowsZip 139.17",
		ciPkg + " TestPackageChecksumsSortedAndArchivesOnly 147.52",
		ciPkg + " TestPackageOneTarget 152.66",
	}
}

func TestRepositoryAllowlistCoversPackagingTests(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	out, stderr, code := runCheckTimes(t, script, timesJSON(packagingTimes()...))
	if code != 0 || out != "" {
		t.Fatalf("code %d, output %q, stderr %q", code, out, stderr)
	}
}

func TestRepositoryAllowlistIsNarrow(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	entries := append(packagingTimes(), ciPkg+" TestSomethingElse 100")
	out, stderr, code := runCheckTimes(t, script, timesJSON(entries...))
	want := ciPkg + " TestSomethingElse took 100.00s, over the 72s limit\n"
	if code != 1 || out != want {
		t.Fatalf("code %d, output %q, stderr %q, want %q", code, out, stderr, want)
	}
	other := "github.com/bengearig/ralph/internal/other"
	out, stderr, code = runCheckTimes(t, script, timesJSON(other+" TestPackageOneTarget 100"))
	want = other + " TestPackageOneTarget took 100.00s, over the 72s limit\n"
	if code != 1 || out != want {
		t.Fatalf("code %d, output %q, stderr %q, want %q", code, out, stderr, want)
	}
}

func TestRepositoryAllowlistEntriesNameRealTests(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	allow, err := os.ReadFile(filepath.Join(root, "scripts", "slow-tests.allow"))
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(path, "_test.go") {
			dirs = append(dirs, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(allow), "\n") {
		n := i + 1
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) < 3 {
			t.Errorf("line %d: want '<suffix> <TestName> <reason>': %q", n, line)
			continue
		}
		suffix, name := fields[0], fields[1]
		found := false
		for _, p := range dirs {
			dir := filepath.ToSlash(filepath.Dir(p))
			dir = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(dir)), "../../")
			if dir != suffix && !strings.HasSuffix(dir, "/"+suffix) {
				continue
			}
			src, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(src), "func "+name+"(") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("line %d: no func %s( in a *_test.go file under %s", n, name, suffix)
		}
	}
}
