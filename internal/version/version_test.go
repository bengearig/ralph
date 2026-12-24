package version

import "testing"

func TestGetDefaults(t *testing.T) {
	t.Parallel()

	if got := Get().Version; got != "dev" {
		t.Fatalf("Version = %q, want %q", got, "dev")
	}
}

func TestGetKeepsStampedCommit(t *testing.T) { // allow-serial: changes the package-level Commit
	old := Commit
	t.Cleanup(func() { Commit = old })
	Commit = "abc123"

	got := Get()
	if got.Commit != "abc123" {
		t.Fatalf("Commit = %q, want %q", got.Commit, "abc123")
	}
	if got.Dirty {
		t.Fatal("Dirty = true, want false")
	}
}

func TestCompatible(t *testing.T) {
	t.Parallel()

	release := Info{Version: "v1.2.3"}
	unreleased := Info{Version: "dev", Commit: "abc123"}
	for name, tt := range map[string]struct {
		a, b Info
		want bool
	}{
		"equal releases":                   {release, release, true},
		"equal releases, other commits":    {Info{Version: "v1.2.3", Commit: "abc123"}, Info{Version: "v1.2.3", Commit: "def456"}, true},
		"unequal releases":                 {release, Info{Version: "v1.2.4"}, false},
		"unequal releases, same commit":    {Info{Version: "v1.2.3", Commit: "abc123"}, Info{Version: "v1.2.4", Commit: "abc123"}, false},
		"pre-release and its release":      {Info{Version: "v1.2.3-rc.1"}, release, false},
		"equal pre-releases":               {Info{Version: "v1.2.3-rc.1"}, Info{Version: "v1.2.3-rc.1"}, true},
		"same commit":                      {unreleased, unreleased, true},
		"same commit, one dirty":           {unreleased, Info{Version: "dev", Commit: "abc123", Dirty: true}, true},
		"same commit, other version names": {unreleased, Info{Version: "v1.2.3+local", Commit: "abc123"}, true},
		"different commits":                {unreleased, Info{Version: "dev", Commit: "def456"}, false},
		"release and unreleased":           {release, unreleased, false},
		"release and unreleased, one commit": {
			Info{Version: "v1.2.3", Commit: "abc123"}, unreleased, false,
		},
		"one without a commit":  {unreleased, Info{Version: "dev"}, false},
		"both without a commit": {Info{Version: "dev"}, Info{Version: "dev"}, false},
		"release and neither":   {release, Info{Version: "dev"}, false},
		"zero":                  {Info{}, Info{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, pair := range [][2]Info{{tt.a, tt.b}, {tt.b, tt.a}} {
				if got := Compatible(pair[0], pair[1]); got != tt.want {
					t.Errorf("Compatible(%+v, %+v) = %t, want %t", pair[0], pair[1], got, tt.want)
				}
			}
		})
	}
}

func TestHeaderValue(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		info Info
		want string
		read Info
	}{
		"release": {
			Info{Version: "v1.2.3", Commit: "abc123"}, "v1.2.3", Info{Version: "v1.2.3"},
		},
		"unreleased": {
			Info{Version: "dev", Commit: "abc123", Dirty: true}, "dev abc123", Info{Version: "dev", Commit: "abc123"},
		},
		"without a commit": {Info{Version: "dev"}, "dev", Info{Version: "dev"}},
		"without a version": {
			Info{Commit: "abc123"}, "dev abc123", Info{Version: "dev", Commit: "abc123"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := tt.info.HeaderValue()
			if got != tt.want {
				t.Errorf("HeaderValue() = %q, want %q", got, tt.want)
			}
			if read := ParseHeader(got); read != tt.read {
				t.Errorf("ParseHeader(%q) = %+v, want %+v", got, read, tt.read)
			}
		})
	}
}

func TestParseHeaderRefusesOtherValues(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"", "  ", "dev abc123 dirty"} {
		if got := ParseHeader(value); got != (Info{}) {
			t.Errorf("ParseHeader(%q) = %+v, want the zero Info", value, got)
		}
	}
}
