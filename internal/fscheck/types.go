package fscheck

import "strings"

const unknownType = "unknown"

// linuxTypes maps statfs magic numbers to file systems.
var linuxTypes = map[uint32]Info{
	0x00006969: {Type: "nfs", Unsafe: true},
	0x0000517b: {Type: "smb", Unsafe: true},
	0xff534d42: {Type: "cifs", Unsafe: true},
	0xfe534d42: {Type: "smb2", Unsafe: true},
	0x01021997: {Type: "9p", Unsafe: true},
	0x65735546: {Type: "fuse", Unsafe: true}, // fuseblk and virtiofs too
	0x5346414f: {Type: "afs", Unsafe: true},  // OpenAFS
	0x6b414653: {Type: "afs", Unsafe: true},  // kAFS
	0x00c36400: {Type: "ceph", Unsafe: true},
	0x0bd00bd0: {Type: "lustre", Unsafe: true},
	0x47504653: {Type: "gpfs", Unsafe: true},
	0x73757245: {Type: "coda", Unsafe: true},

	0x0000ef53: {Type: "ext4"}, // shared with ext2 and ext3
	0x58465342: {Type: "xfs"},
	0x9123683e: {Type: "btrfs"},
	0x01021994: {Type: "tmpfs"},
	0x794c7630: {Type: "overlay"},
	0x2fc12fc1: {Type: "zfs"},
}

func linuxInfo(magic uint32) Info {
	if info, ok := linuxTypes[magic]; ok {
		return info
	}
	return Info{Type: unknownType}
}

var darwinUnsafe = map[string]bool{
	"nfs": true, "smbfs": true, "afpfs": true, "webdav": true, "macfuse": true, "osxfuse": true,
}

func darwinInfo(name string) Info {
	if name == "" {
		return Info{Type: unknownType}
	}
	return Info{Type: name, Unsafe: darwinUnsafe[name]}
}

// Drive types of the Windows GetDriveType call.
const (
	driveRemovable = 2
	driveFixed     = 3
	driveRemote    = 4
	driveCDROM     = 5
	driveRAMDisk   = 6
)

func windowsDriveInfo(driveType uint32) Info {
	switch driveType {
	case driveRemote:
		return Info{Type: "remote", Unsafe: true}
	case driveRemovable:
		return Info{Type: "removable"}
	case driveFixed:
		return Info{Type: "fixed"}
	case driveCDROM:
		return Info{Type: "cdrom"}
	case driveRAMDisk:
		return Info{Type: "ramdisk"}
	}
	return Info{Type: unknownType}
}

// isUNC reports whether a Windows path names a network share; \\?\C:\ and
// \\.\ forms are local.
func isUNC(path string) bool {
	p := strings.ReplaceAll(path, "/", `\`)
	if !strings.HasPrefix(p, `\\`) {
		return false
	}
	rest := p[2:]
	if strings.HasPrefix(rest, `?\`) || strings.HasPrefix(rest, `.\`) {
		return len(rest) >= 6 && strings.EqualFold(rest[2:6], `UNC\`)
	}
	return true
}
