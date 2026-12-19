package claudecode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// shippedCommands maps a command file name to the SHA-256 digests of its
// earlier released versions, so reinstalling replaces copies nobody edited.
// Add a digest whenever a template changes after a release.
var shippedCommands = map[string][]string{}

func commandDigest(content []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

func shippedEarlier(table map[string][]string, name string, content []byte) bool {
	return slices.Contains(table[name], commandDigest(content))
}

// NewWithEarlier returns a Harness that treats command files whose digest is
// listed for their file name as unmodified copies of an earlier version.
func NewWithEarlier(earlier map[string][]string) *Harness { return &Harness{earlier: earlier} }

// CommandDigest returns the digest recorded for a shipped command file.
func CommandDigest(content []byte) string { return commandDigest(content) }
