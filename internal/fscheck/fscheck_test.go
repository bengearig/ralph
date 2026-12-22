package fscheck

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixed(info Info, err error) Detector {
	return func(string) (Info, error) { return info, err }
}

func TestUnsafeTypes(t *testing.T) {
	t.Parallel()
	for magic, name := range map[uint32]string{
		0x6969: "nfs", 0x517b: "smb", 0xff534d42: "cifs", 0xfe534d42: "smb2", 0x01021997: "9p",
		0x65735546: "fuse", 0x5346414f: "afs", 0x6b414653: "afs", 0x00c36400: "ceph",
		0x0bd00bd0: "lustre", 0x47504653: "gpfs", 0x73757245: "coda",
	} {
		if got := linuxInfo(magic); got != (Info{Type: name, Unsafe: true}) {
			t.Errorf("linuxInfo(%#x) = %+v, want unsafe %s", magic, got, name)
		}
	}
	for magic, name := range map[uint32]string{
		0xef53: "ext4", 0x58465342: "xfs", 0x9123683e: "btrfs", 0x01021994: "tmpfs",
		0x12345678: "unknown", 0: "unknown",
	} {
		if got := linuxInfo(magic); got != (Info{Type: name}) {
			t.Errorf("linuxInfo(%#x) = %+v, want safe %s", magic, got, name)
		}
	}
	for _, name := range []string{"nfs", "smbfs", "afpfs", "webdav", "macfuse", "osxfuse"} {
		if got := darwinInfo(name); got != (Info{Type: name, Unsafe: true}) {
			t.Errorf("darwinInfo(%q) = %+v, want unsafe", name, got)
		}
	}
	for _, name := range []string{"apfs", "hfs", "tmpfs"} {
		if got := darwinInfo(name); got != (Info{Type: name}) {
			t.Errorf("darwinInfo(%q) = %+v, want safe", name, got)
		}
	}
	if got := darwinInfo(""); got != (Info{Type: "unknown"}) {
		t.Errorf("darwinInfo(\"\") = %+v", got)
	}
	for driveType, want := range map[uint32]Info{
		0: {Type: "unknown"}, 1: {Type: "unknown"}, 2: {Type: "removable"}, 3: {Type: "fixed"},
		4: {Type: "remote", Unsafe: true}, 5: {Type: "cdrom"}, 6: {Type: "ramdisk"},
	} {
		if got := windowsDriveInfo(driveType); got != want {
			t.Errorf("windowsDriveInfo(%d) = %+v, want %+v", driveType, got, want)
		}
	}
	for path, want := range map[string]bool{
		`\\server\share\ralph.db`: true, `//server/share/ralph.db`: true,
		`\\?\UNC\server\share\ralph.db`: true, `\\?\unc\server\share`: true,
		`\\?\C:\work\ralph.db`: false, `\\.\C:\ralph.db`: false, `C:\work\ralph.db`: false,
		`\work\ralph.db`: false, `ralph.db`: false, ``: false,
	} {
		if got := isUNC(path); got != want {
			t.Errorf("isUNC(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestCheckAllowOverrides(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	nfs := fixed(Info{Type: "nfs", Unsafe: true}, nil)
	if err := CheckWith(path, false, nfs); !errors.Is(err, ErrUnsafeFileSystem) {
		t.Errorf("allow false: err = %v", err)
	}
	if err := CheckWith(path, true, nfs); err != nil {
		t.Errorf("allow true: err = %v", err)
	}
	if err := CheckWith(path, false, fixed(Info{Type: "ext4"}, nil)); err != nil {
		t.Errorf("safe: err = %v", err)
	}
}

func TestCheckMessageNamesPathTypeAndSetting(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	err := CheckWith(path, false, fixed(Info{Type: "9p", Unsafe: true}, nil))
	want := "database " + path + " is on a 9p file system, where SQLite locking is not reliable; " +
		"use a local path, or set storage.allow_unsafe_path to true at your own risk"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestCheckUsesNearestExistingAncestor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	existing := filepath.Join(dir, "ralph.db")
	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		filepath.Join(dir, "a", "b", "ralph.db"): dir,
		filepath.Join(dir, "new.db"):             dir,
		existing:                                 existing,
	} {
		var seen []string
		err := CheckWith(path, false, func(p string) (Info, error) {
			seen = append(seen, p)
			return Info{Type: "nfs", Unsafe: true}, nil
		})
		if len(seen) != 1 || seen[0] != want {
			t.Errorf("%s: detected %q, want %q", path, seen, want)
		}
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("err = %v, want it to name %s", err, path)
		}
	}
}

func TestCheckPassesWhenTypeUnreadable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	failing := fixed(Info{Type: "nfs", Unsafe: true}, errors.New("statfs failed"))
	if err := CheckWith(filepath.Join(dir, "ralph.db"), false, failing); err != nil {
		t.Errorf("detector error: %v", err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A file in place of a directory fails differently between platforms; either way it passes.
	if err := CheckWith(filepath.Join(file, "ralph.db"), false, fixed(Info{}, nil)); err != nil {
		t.Errorf("unreadable ancestor: %v", err)
	}
}

func TestFileSystemOfTempDirIsSafe(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing", "ralph.db")
	info, err := FileSystem(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Type == "" || info.Unsafe {
		t.Errorf("FileSystem = %+v, want a safe type", info)
	}
	if err := Check(path, false); err != nil {
		t.Error(err)
	}
}
