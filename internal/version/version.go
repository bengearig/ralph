// Package version reports the build's version and source revision.
package version

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// Header carries a build's HeaderValue in API requests and responses.
const Header = "Ralph-Version"

var tagPattern = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.-]+))?$`)

// Version and Commit are set at build time with -ldflags -X.
var (
	Version = "dev"
	Commit  = ""
)

// Info describes the running build.
type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
}

// Get returns the build's Info, falling back to the embedded VCS data when no commit was stamped.
func Get() Info {
	info := Info{Version: Version, Commit: Commit}
	if info.Commit != "" {
		return info
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return info
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			info.Commit = s.Value
		case "vcs.modified":
			info.Dirty = s.Value == "true"
		}
	}
	return info
}

// SplitTag returns a release tag followed by its major, minor, patch and suffix,
// or nil when tag is not one.
func SplitTag(tag string) []string { return tagPattern.FindStringSubmatch(tag) }

// Release reports whether i is a released version.
func (i Info) Release() bool { return tagPattern.MatchString(i.Version) }

// HeaderValue identifies i in Header: a release by its version, another build
// by its version and commit.
func (i Info) HeaderValue() string {
	v := i.Version
	if v == "" {
		v = "dev"
	}
	if i.Release() || i.Commit == "" {
		return v
	}
	return v + " " + i.Commit
}

// ParseHeader reads a HeaderValue. A value that is not one gives the zero Info,
// which is compatible with no build.
func ParseHeader(value string) Info {
	switch fields := strings.Fields(value); len(fields) {
	case 1:
		return Info{Version: fields[0]}
	case 2:
		return Info{Version: fields[0], Commit: fields[1]}
	}
	return Info{}
}

// Compatible reports whether a client and a server of these builds may talk:
// releases of the same version, or unreleased builds of the same commit, whether
// or not either tree was dirty.
func Compatible(a, b Info) bool {
	if a.Release() || b.Release() {
		return a.Version == b.Version
	}
	return a.Commit != "" && a.Commit == b.Commit
}
