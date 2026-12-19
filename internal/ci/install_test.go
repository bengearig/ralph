package ci

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/release"
)

func scriptPath(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "scripts", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallScript(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the install script test needs a POSIX shell")
	}
	for _, tool := range []string{"sh", "python3", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		if _, err := exec.LookPath("shasum"); err != nil {
			t.Skip("neither sha256sum nor shasum found")
		}
	}

	out, err := exec.CommandContext(t.Context(), "sh", scriptPath(t, "install_test.sh")).CombinedOutput()
	if err != nil {
		t.Fatalf("install_test.sh failed: %v\n%s", err, out)
	}
}

func TestInstallScriptsAgree(t *testing.T) {
	t.Parallel()

	shPath := scriptPath(t, "install.sh")
	psPath := scriptPath(t, "install.ps1")
	sh, err := os.ReadFile(shPath)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := os.ReadFile(psPath)
	if err != nil {
		t.Fatal(err)
	}
	defaultBase := fmt.Sprintf("https://github.com/%s/%s", release.Owner, release.Repo)

	tests := []struct {
		name    string
		script  []byte
		binary  *regexp.Regexp
		baseURL *regexp.Regexp
	}{
		{
			"install.sh", sh,
			regexp.MustCompile(`(?m)^BINARY=(\S+)$`),
			regexp.MustCompile(`RALPH_RELEASES_URL:-(\S+?)\}`),
		},
		{
			"install.ps1", ps,
			regexp.MustCompile(`(?m)^\$BINARY = '([^']+)'$`),
			regexp.MustCompile(`\$base = '([^']+)'`),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tc.binary.FindSubmatch(tc.script)
			if m == nil {
				t.Fatalf("%s has no BINARY assignment", tc.name)
			}
			if string(m[1]) != names.Binary {
				t.Errorf("%s BINARY = %q, want names.Binary %q", tc.name, m[1], names.Binary)
			}
			m = tc.baseURL.FindSubmatch(tc.script)
			if m == nil {
				t.Fatalf("%s has no default releases base URL", tc.name)
			}
			if string(m[1]) != defaultBase {
				t.Errorf("%s default releases base URL = %q, want %q", tc.name, m[1], defaultBase)
			}
		})
	}

	t.Run("sh syntax", func(t *testing.T) {
		t.Parallel()
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip("sh not found")
		}
		if out, err := exec.CommandContext(t.Context(), "sh", "-n", shPath).CombinedOutput(); err != nil {
			t.Errorf("sh -n install.sh: %v\n%s", err, out)
		}
	})

	t.Run("powershell syntax", func(t *testing.T) {
		t.Parallel()
		pwsh, err := exec.LookPath("pwsh")
		if err != nil {
			t.Skip("pwsh not found; install.ps1 was not parsed")
		}
		script := `$e = $null; [void][System.Management.Automation.Language.Parser]::ParseFile($env:INSTALL_PS1, [ref]$null, [ref]$e); if ($e.Count -gt 0) { $e | ForEach-Object { [Console]::Error.WriteLine($_.ToString()) }; exit 1 }`
		cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-Command", script)
		cmd.Env = append(os.Environ(), "INSTALL_PS1="+psPath)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("parsing install.ps1: %v\n%s", err, out)
		}
	})
}
