package config

import (
	"strings"

	"github.com/bengearig/ralph/internal/names"
)

// Template returns a project config file with every default setting
// commented out, for people to uncomment and edit.
func Template() []byte {
	var b strings.Builder
	b.WriteString("# " + names.Binary + " configuration; uncomment a line to change it.\n")
	for _, line := range strings.Split(strings.TrimRight(string(defaultsYAML), "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			line = "# " + line
		}
		b.WriteString(line + "\n")
	}
	return []byte(b.String())
}
