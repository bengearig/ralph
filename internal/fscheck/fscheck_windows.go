//go:build windows

package fscheck

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

func detect(path string) (Info, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Info{}, err
	}
	if isUNC(abs) {
		return Info{Type: "UNC", Unsafe: true}, nil
	}
	name, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return Info{}, err
	}
	// The volume root is never longer than the path plus a trailing separator.
	root := make([]uint16, max(len(abs)+2, windows.MAX_PATH+1))
	if err := windows.GetVolumePathName(name, &root[0], uint32(len(root))); err != nil {
		return Info{}, err
	}
	return windowsDriveInfo(windows.GetDriveType(&root[0])), nil
}
