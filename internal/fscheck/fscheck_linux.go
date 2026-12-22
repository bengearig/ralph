//go:build linux

package fscheck

import "golang.org/x/sys/unix"

func detect(path string) (Info, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Info{}, err
	}
	// The field's width and sign vary by architecture.
	return linuxInfo(uint32(st.Type)), nil
}
