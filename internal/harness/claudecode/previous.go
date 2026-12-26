package claudecode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// shippedCommands maps a command file name to the SHA-256 digests of every
// version ralph has shipped, the current one included, so reinstalling replaces
// copies nobody edited. Only add entries.
var shippedCommands = map[string][]string{
	"articulate.md": {
		"eea8adcefd51d4eb072af264c94a0e985c7483b6731a3455f3d66c99af490dc4",
		"13a8a2f99c3416077c936c0ce97008e11be0a3472c2b98de73d00d00e3624515",
	},
	"import.md": {
		"604172909b6d496cac3645fa1805ad675cf6cece3d485e182a431a245a08ada1",
		"32fff6c7d2256e7e55fb9d838eee37ac11958817095ab87ea89ac36a1ad4c811",
	},
	"receive.md": {
		"0e7553d4cf0171bd4f942ddd7d847f2c1a44fbbf297c40f38b090f453a7b1293",
		"d39a25c59b9cf469b58754e14ff4e7f1ecc5600142915ed3b3bb47cef58c04ac",
		"eaa71337a20060cb08b304ab9dcfb52e41300fc5486c6b4584b4a81fbabca01a",
		"35213078bee4662737fc87523d83e596edf8179c1b0a0660e737d7f4471a07ab",
	},
	"reconcile.md": {
		"05b37d4ff20e83c4509eb707240e2be5601f5e8e556a6ef7f0368673f0394cdf",
		"aa667a1f90778dd9d1dd2ac5010a4280f02a182ba50d51c2dc2e1f59bd9bad5e",
		"26a2080836a9d67960747524d20c6ec98c20f38ead29e35565497b85b2fe3bbf",
	},
	"search.md": {
		"3e2cb4fb924b22674c875a8c0e1be620d3985797cb22172cef6132bb8cca8572",
		"b3e9d3d25eed5c35c86641498ee273bda599fb54eaad1f69413c1578842aa27f",
	},
	"status.md": {
		"093838024f7143518e49b7eef60d28d0ab214c7dd91900388aa0bb84fcdfd60a",
		"21519eea4eed7a6520e951b072133f0939801e051980917a4becf02734ffe93a",
	},
}

func normalizeEOL(content []byte) []byte {
	return bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
}

func commandDigest(content []byte) string {
	sum := sha256.Sum256(normalizeEOL(content))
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

// IsShipped reports whether content is a version of the command file that ralph
// has shipped.
func IsShipped(name string, content []byte) bool {
	return shippedEarlier(shippedCommands, name, content)
}
