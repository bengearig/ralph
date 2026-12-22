package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/service"
)

// writeJSON writes v as indented JSON followed by a newline.
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeTable prints rows under headers in aligned columns.
func writeTable(w io.Writer, headers []string, rows [][]string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if err := writeTabbed(tw, headers); err != nil {
		return err
	}
	for _, row := range rows {
		if err := writeTabbed(tw, row); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func writeTabbed(tw *tabwriter.Writer, cells []string) error {
	for i, c := range cells {
		if i > 0 {
			if _, err := io.WriteString(tw, "\t"); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(tw, c); err != nil {
			return err
		}
	}
	_, err := io.WriteString(tw, "\n")
	return err
}

// keyValue is one line of a writeKeyValues block.
type keyValue struct{ Key, Value string }

// writeKeyValues prints pairs as "key:  value" lines with the values aligned.
func writeKeyValues(w io.Writer, pairs []keyValue) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, p := range pairs {
		if _, err := fmt.Fprintf(tw, "%s:\t%s\n", p.Key, p.Value); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// writeResourceFields is writeKeyValues for a resource whose first pair is its
// ID, with the IDs it has in other clones on a line after that one.
func writeResourceFields(w io.Writer, pairs []keyValue, origins []service.OriginIDView) error {
	if len(origins) == 0 {
		return writeKeyValues(w, pairs)
	}
	// Aligned as one block first, which a line without a tab would split.
	var b strings.Builder
	if err := writeKeyValues(&b, pairs); err != nil {
		return err
	}
	also := make([]string, len(origins))
	for i, o := range origins {
		also[i] = fmt.Sprintf("%s in %.8s", o.ID, o.Store)
	}
	first, rest, _ := strings.Cut(b.String(), "\n")
	_, err := fmt.Fprintf(w, "%s\nalso %s\n%s", first, strings.Join(also, ", "), rest)
	return err
}

// writeCardLine prints a view's card: its key and URL, what it is pending, and
// the last error on an indented line. It prints nothing without a card.
func writeCardLine(w io.Writer, c *service.CardView) error {
	if c == nil {
		return nil
	}
	line := "card: "
	if c.Key == "" {
		line += "(none yet)"
	} else {
		line += c.Key + " " + c.URL
	}
	if c.Pending != "" {
		line += " (pending " + c.Pending + ")"
	}
	if _, err := fmt.Fprintln(w, line); err != nil {
		return err
	}
	if c.LastError != "" {
		_, err := fmt.Fprintf(w, "  %s\n", strings.ReplaceAll(c.LastError, "\n", "\n  "))
		return err
	}
	return nil
}

// cardCell is the CARD column of a list row.
func cardCell(c *service.CardView) string {
	if c == nil || c.Key == "" {
		return "-"
	}
	return c.Key
}

// withCardColumn inserts a CARD column before the last one, the title.
func withCardColumn(header []string, rows [][]string, cards []*service.CardView) ([]string, [][]string) {
	n := len(header) - 1
	header = append(append(append([]string{}, header[:n]...), "CARD"), header[n:]...)
	for i, r := range rows {
		rows[i] = append(append(append([]string{}, r[:n]...), cardCell(cards[i])), r[n:]...)
	}
	return header, rows
}

// cardColumn reports whether lists show the CARD column.
func (a *app) cardColumn() bool { return a.cfg.TaskManager.Provider != config.TaskManagerNone }
