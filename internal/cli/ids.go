package cli

import "github.com/bengearig/ralph/internal/domain"

// parseID reads a display ID such as "T-12", in any case, or a bare number.
func parseID(kind domain.Kind, arg string) (int64, error) {
	return domain.ParseID(kind, arg)
}
