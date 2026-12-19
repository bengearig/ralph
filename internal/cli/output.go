package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"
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
