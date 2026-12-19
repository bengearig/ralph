package pr

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ParseRemoteURL splits a git remote URL into its lower-cased host and path
// segments. It accepts http, https, ssh:// and scp-like URLs. Userinfo is
// discarded and never appears in an error.
func ParseRemoteURL(raw string) (host string, segments []string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, errors.New("remote URL is empty")
	}
	var path string
	if strings.Contains(raw, "://") {
		u, perr := url.Parse(raw)
		if perr != nil {
			return "", nil, errors.New("remote URL is not a valid URL")
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "ssh":
		default:
			return "", nil, fmt.Errorf("remote URL scheme %q is not supported; use http, https, ssh or user@host:path", u.Scheme)
		}
		host, path = u.Hostname(), u.Path
		if host == "" {
			return "", nil, errors.New("remote URL has no host")
		}
	} else {
		hostPart, p, ok := strings.Cut(raw, ":")
		if !ok || hostPart == "" || strings.ContainsAny(hostPart, `/\`) {
			return "", nil, errors.New("remote URL is not a http, https, ssh or scp-like URL (a local path has no pull request host)")
		}
		if i := strings.LastIndex(hostPart, "@"); i >= 0 {
			hostPart = hostPart[i+1:]
		}
		if hostPart == "" {
			return "", nil, errors.New("remote URL has no host")
		}
		host, path = hostPart, p
	}
	for _, s := range strings.Split(path, "/") {
		if s != "" {
			segments = append(segments, s)
		}
	}
	if n := len(segments); n > 0 {
		if segments[n-1] = strings.TrimSuffix(segments[n-1], ".git"); segments[n-1] == "" {
			segments = segments[:n-1]
		}
	}
	if len(segments) == 0 {
		return "", nil, errors.New("remote URL has no repository path")
	}
	return strings.ToLower(host), segments, nil
}

// SplitOwnerRepo parses raw and requires it to be wantHost/<owner>/<repo>.
func SplitOwnerRepo(raw, wantHost string) (Coordinates, error) {
	host, segments, err := ParseRemoteURL(raw)
	if err != nil {
		return Coordinates{}, err
	}
	if host != wantHost || len(segments) != 2 {
		return Coordinates{}, fmt.Errorf("remote URL %s/%s is not a %s repository URL (expected %s/<owner>/<repo>)", host, strings.Join(segments, "/"), wantHost, wantHost)
	}
	return Coordinates{Namespace: segments[0], Repository: segments[1]}, nil
}
