package ci

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/names"
)

const packageTag = "v0.0.1-test"

const nativeOnlyEnv = "CI_NATIVE_ONLY"

func skipCrossPlatform(t *testing.T) {
	t.Helper()
	if os.Getenv(nativeOnlyEnv) != "" {
		t.Skipf("builds for another platform; skipped because %s is set", nativeOnlyEnv)
	}
}

func requirePackagingTools(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("packaging tests run go build; skipped with -short")
	}
	for _, tool := range []string{"sh", "go", "git", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		if _, err := exec.LookPath("shasum"); err != nil {
			t.Skip("neither sha256sum nor shasum found")
		}
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "package-release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return script
}

func runPackage(t *testing.T, script, dist, targets string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "DIST_DIR="+dist, "RELEASE_TARGETS="+targets)
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatal(err)
		}
		code = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), code
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	return got
}

func TestPackageRejectsBadTags(t *testing.T) {
	t.Parallel()
	script := requirePackagingTools(t)

	tests := []struct {
		name string
		args []string
	}{
		{"no argument", nil},
		{"two arguments", []string{"v1.2.3", "v1.2.4"}},
		{"major only", []string{"v1"}},
		{"major minor", []string{"v1.2"}},
		{"no v", []string{"1.2.3"}},
		{"build metadata", []string{"v1.2.3+meta"}},
		{"empty suffix", []string{"v1.2.3-"}},
		{"newline", []string{"v1.2.3\nv1.2.4"}},
		{"trailing space", []string{"v1.2.3 "}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dist := filepath.Join(t.TempDir(), "dist")
			stdout, stderr, code := runPackage(t, script, dist, "linux/amd64", tc.args...)
			if code != 2 {
				t.Errorf("exit code = %d, want 2; stderr:\n%s", code, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if _, err := os.Stat(dist); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("output directory was created (stat error %v)", err)
			}
		})
	}
}

func TestPackageOneTarget(t *testing.T) {
	t.Parallel()
	script := requirePackagingTools(t)

	dist := t.TempDir()
	stdout, stderr, code := runPackage(t, script, dist, "linux/amd64", packageTag)
	if code != 0 {
		t.Fatalf("exit code = %d; stderr:\n%s", code, stderr)
	}
	archiveName := names.Binary + "_" + packageTag + "_linux_amd64.tar.gz"
	if got, want := dirNames(t, dist), []string{"checksums.txt", archiveName}; !slices.Equal(got, want) {
		t.Fatalf("directory = %v, want %v", got, want)
	}
	wantPaths := filepath.Join(dist, archiveName) + "\n" + filepath.Join(dist, "checksums.txt") + "\n"
	if stdout != wantPaths {
		t.Errorf("stdout = %q, want %q", stdout, wantPaths)
	}

	archivePath := filepath.Join(dist, archiveName)
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	checksums, err := os.ReadFile(filepath.Join(dist, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(sum[:]) + "  " + archiveName + "\n"; string(checksums) != want {
		t.Errorf("checksums.txt = %q, want %q", checksums, want)
	}

	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Name != names.Binary {
		t.Errorf("entry name = %q, want %q", hdr.Name, names.Binary)
	}
	if hdr.FileInfo().Mode().Perm() != 0o755 {
		t.Errorf("entry mode = %v, want 0755", hdr.FileInfo().Mode().Perm())
	}
	bin := filepath.Join(t.TempDir(), names.Binary)
	out, err := os.OpenFile(bin, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, tr); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Errorf("archive has more than one entry (next error %v)", err)
	}

	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return
	}
	got, err := exec.CommandContext(t.Context(), bin, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("version: %v\n%s", err, got)
	}
	if !strings.Contains(string(got), packageTag) {
		t.Errorf("version output = %q, want it to contain %q", got, packageTag)
	}
}

func TestPackageWindowsZip(t *testing.T) {
	t.Parallel()
	skipCrossPlatform(t)
	script := requirePackagingTools(t)
	if _, err := exec.LookPath("zip"); err != nil {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("neither zip nor python3 found")
		}
	}

	dist := t.TempDir()
	_, stderr, code := runPackage(t, script, dist, "windows/amd64", packageTag)
	if code != 0 {
		t.Fatalf("exit code = %d; stderr:\n%s", code, stderr)
	}
	archiveName := names.Binary + "_" + packageTag + "_windows_amd64.zip"
	if got, want := dirNames(t, dist), []string{"checksums.txt", archiveName}; !slices.Equal(got, want) {
		t.Fatalf("directory = %v, want %v", got, want)
	}
	zr, err := zip.OpenReader(filepath.Join(dist, archiveName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = zr.Close() })
	if len(zr.File) != 1 || zr.File[0].Name != names.Binary+".exe" {
		var got []string
		for _, f := range zr.File {
			got = append(got, f.Name)
		}
		t.Errorf("zip entries = %v, want [%s.exe]", got, names.Binary)
	}
}

func TestPackageChecksumsSortedAndArchivesOnly(t *testing.T) {
	t.Parallel()
	skipCrossPlatform(t)
	script := requirePackagingTools(t)

	dist := t.TempDir()
	_, stderr, code := runPackage(t, script, dist, "linux/arm64 linux/amd64", packageTag)
	if code != 0 {
		t.Fatalf("exit code = %d; stderr:\n%s", code, stderr)
	}
	data, err := os.ReadFile(filepath.Join(dist, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	var files []string
	for _, line := range lines {
		hash, file, ok := strings.Cut(line, "  ")
		if !ok || len(hash) != 64 {
			t.Fatalf("line %q is not in sha256sum format", line)
		}
		files = append(files, file)
	}
	want := []string{
		names.Binary + "_" + packageTag + "_linux_amd64.tar.gz",
		names.Binary + "_" + packageTag + "_linux_arm64.tar.gz",
	}
	if !slices.Equal(files, want) {
		t.Errorf("checksummed files = %v, want %v", files, want)
	}
}

func TestPackageUnsupportedTarget(t *testing.T) {
	t.Parallel()
	script := requirePackagingTools(t)

	dist := t.TempDir()
	_, stderr, code := runPackage(t, script, dist, "plan9/amd64", packageTag)
	if code == 0 {
		t.Fatal("exit code = 0, want failure")
	}
	if !strings.Contains(stderr, "plan9/amd64") {
		t.Errorf("stderr = %q, want it to name plan9/amd64", stderr)
	}
	if got := dirNames(t, dist); len(got) != 0 {
		t.Errorf("directory = %v, want empty", got)
	}
}

func TestReleaseNamesAgree(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(filepath.Join("..", "..", "cmd"))
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if !slices.Equal(dirs, []string{names.Binary}) {
		t.Errorf("directories under cmd/ = %v, want [%s]", dirs, names.Binary)
	}
}
