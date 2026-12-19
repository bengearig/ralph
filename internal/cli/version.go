package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

const shortCommitLen = 12

func (a *builder) versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := version.Get()
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(a.rt.Out).Encode(info)
			}
			line := names.Binary + " " + info.Version
			if info.Commit != "" {
				line += " (" + info.Commit[:min(shortCommitLen, len(info.Commit))] + ")"
			}
			if info.Dirty {
				line += " dirty"
			}
			_, err = fmt.Fprintln(a.rt.Out, line)
			return err
		},
	}
}
