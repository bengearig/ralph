// Command fakecli is a small cobra program that the parity tests inventory.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func main() {
	if err := newRoot().Execute(); err != nil {
		os.Exit(1)
	}
}

func envState() string {
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "RALPH_") {
			return "leaked"
		}
	}
	if !strings.HasPrefix(filepath.Base(os.Getenv("HOME")), "parity-home-") {
		return "leaked"
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) > 0 {
		return "leaked"
	}
	return "clean"
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "fakecli",
		Short: "A fake CLI",
		Long: `fakecli is a small program with nested commands.

It exists so the parity tests have something real to inventory.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().String("config", "", "extra configuration file")
	root.PersistentFlags().Bool("json", false, "write results as JSON")
	root.PersistentFlags().String("project-dir", "", "project directory (default: the working directory)")

	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "fakecli 1.0.0 env=%s\nsecond line\n", envState())
			return err
		},
	})

	list := &cobra.Command{
		Use:   "list",
		Short: "List things",
		Long: `List things in order.

With --watch the list is shown again whenever it changes.

Exit codes: 0 on success, 3 when a person is needed,
1 on errors.`,
		RunE: func(*cobra.Command, []string) error { return nil },
	}
	list.Flags().BoolP("watch", "w", false, "poll and show the list again\nwhenever it changes")
	list.Flags().Duration("interval", time.Second, "how often to poll")
	list.Flags().StringSlice("status", []string{"a", "b"}, "only these statuses")
	list.Flags().String("name", "ralph-next", "name to filter by")
	list.Flags().Int("limit", 0, "maximum rows")
	list.Flags().Float64("ratio", 0.5, "ratio of rows")
	list.Flags().StringArray("tag", nil, "tags to match")

	nested := &cobra.Command{Use: "nested", Short: "Nested commands"}
	show := &cobra.Command{
		Use:   "show <id> [name]",
		Short: "Show one thing",
		Args:  cobra.RangeArgs(1, 2),
		RunE:  func(*cobra.Command, []string) error { return nil },
	}
	show.Flags().Bool("all", true, "include everything")
	deep := &cobra.Command{Use: "deep", Short: "Deeper commands"}
	deep.AddCommand(&cobra.Command{
		Use:   "leaf",
		Short: "A leaf command",
		RunE:  func(*cobra.Command, []string) error { return nil },
	})
	sub := &cobra.Command{
		Use:   "sub",
		Short: "A subcommand",
		RunE: func(*cobra.Command, []string) error {
			return nil
		},
	}
	nested.AddCommand(show, deep, sub)

	if filepath.Base(os.Args[0]) == "fakecli-broken" {
		sub.SetHelpFunc(func(*cobra.Command, []string) {
			fmt.Fprintln(os.Stderr, "boom")
			os.Exit(1)
		})
	}

	root.AddCommand(list, nested)
	root.AddCommand(shapeCommands()...)
	return root
}

// shapeCommands are hidden so that they stay out of the help inventory.
func shapeCommands() []*cobra.Command {
	data := &cobra.Command{
		Use:    "data",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), `{
  "id": "T-1",
  "count": 3,
  "done": false,
  "owner": null,
  "meta": {"a": {"b": "x"}},
  "tags": [],
  "mixed": 1,
  "notes": [{"kind": "NOTE", "body": "x"}, {"kind": "ITERATION", "extra": true}]
}`)
			return err
		},
	}
	list := &cobra.Command{
		Use:    "datalist",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), `[{"id": 1}, {"id": 2, "name": "n"}]`)
			return err
		},
	}
	fail := &cobra.Command{
		Use:    "fail",
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			fmt.Fprintln(os.Stderr, "boom: it failed")
			fmt.Fprintln(os.Stderr, "second line")
			os.Exit(3)
			return nil
		},
	}
	text := &cobra.Command{
		Use:    "text",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(os.Stderr, "warning: plain text")
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "not json at all")
			return err
		},
	}
	env := &cobra.Command{
		Use:    "env",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "{%q: true}\n", "env_"+envState())
			return err
		},
	}
	args := &cobra.Command{
		Use:    "args",
		Hidden: true,
		Args:   cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, _ := cmd.Flags().GetString("project-dir")
			doc := map[string]any{"project_dir=" + dir: true}
			for _, a := range args {
				doc["arg="+a] = true
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(doc)
		},
	}
	return []*cobra.Command{data, list, fail, text, env, args}
}
