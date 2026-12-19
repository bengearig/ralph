package release

// Release is a published release.
type Release struct {
	Tag        string
	Prerelease bool
	Body       string
	Assets     []Asset
}

// Asset is a file attached to a release.
type Asset struct {
	Name string
	URL  string
	Size int64
}
