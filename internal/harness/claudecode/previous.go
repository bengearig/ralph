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
