package harness_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	_ "github.com/bengearig/ralph/internal/harness/claudecode"
)

type fakeInstaller struct{}

func (fakeInstaller) Install(string, harness.InstallOptions) ([]harness.Change, error) {
	return nil, nil
}

var registerInstallers sync.Once

func TestRegistry(t *testing.T) {
	t.Parallel()
	factory := func(*config.Config) (harness.Installer, error) { return fakeInstaller{}, nil }
	registerInstallers.Do(func() {
		harness.RegisterInstaller("test-registry-b", factory)
		harness.RegisterInstaller("test-registry-a", factory)
	})

	got, err := harness.NewInstaller("test-registry-a", &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(fakeInstaller); !ok {
		t.Errorf("NewInstaller returned %T", got)
	}

	_, err = harness.NewInstaller("nope", &config.Config{})
	if err == nil || !strings.Contains(err.Error(), `unknown harness "nope"`) || !strings.Contains(err.Error(), "claude_code") {
		t.Errorf("unknown name: err = %v", err)
	}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("duplicate registration did not panic")
			}
		}()
		harness.RegisterInstaller("test-registry-a", factory)
	}()

	names := harness.InstallerNames()
	if !slices.IsSorted(names) || !slices.Contains(names, "claude_code") || !slices.Contains(names, "test-registry-a") {
		t.Errorf("InstallerNames = %v", names)
	}
}
