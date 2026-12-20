package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
)

func (a *builder) configCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect how configuration is resolved",
	}
	cmd.AddCommand(a.configPathCommand(), a.configShowCommand(), a.configStepsCommand(), a.configValidateCommand())
	return cmd
}

// loadLogged loads configuration and logs how many layers contributed.
func (a *builder) loadLogged() (*config.Loaded, error) {
	loaded, err := a.load()
	if err != nil {
		return nil, err
	}
	present := 0
	for _, l := range loaded.Layers {
		if l.Present {
			present++
		}
	}
	a.log.Debug("config loaded", "layers", present)
	return loaded, nil
}

func (a *builder) configPathCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "List the configuration layers and whether each is present",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded, err := a.loadLogged()
			if err != nil {
				return err
			}
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(a.rt.Out).Encode(loaded.Layers)
			}
			for _, l := range loaded.Layers {
				state := "absent"
				if l.Present {
					state = "present"
				}
				if l.Path == "" {
					_, err = fmt.Fprintf(a.rt.Out, "%s %s\n", l.Name, state)
				} else {
					_, err = fmt.Fprintf(a.rt.Out, "%s %s %s\n", l.Name, l.Path, state)
				}
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func (a *builder) configShowCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded, err := a.loadLogged()
			if err != nil {
				return err
			}
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(a.rt.Out).Encode(loaded.Config)
			}
			y, err := loaded.YAML()
			if err != nil {
				return err
			}
			_, err = a.rt.Out.Write(y)
			return err
		},
	}
}

func (a *builder) configStepsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "steps",
		Short: "Show the effective harness and model for each step",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded, err := a.loadLogged()
			if err != nil {
				return err
			}
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			steps := config.Steps()
			resolved := make([]config.StepResolution, 0, len(steps))
			for _, step := range steps {
				r, err := loaded.Config.ResolveStep(step)
				if err != nil {
					return err
				}
				resolved = append(resolved, r)
			}
			if asJSON {
				return writeJSON(a.rt.Out, resolved)
			}
			rows := make([][]string, len(resolved))
			for i, r := range resolved {
				model := r.Model
				if model == "" {
					model = "(harness default)"
				}
				rows[i] = []string{string(r.Step), r.Harness, model}
			}
			return writeTable(a.rt.Out, []string{"STEP", "HARNESS", "MODEL"}, rows)
		},
	}
}

func (a *builder) configValidateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Load and validate the configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := a.loadLogged(); err != nil {
				return err
			}
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(a.rt.Out).Encode(map[string]bool{"valid": true})
			}
			_, err = fmt.Fprintln(a.rt.Out, "configuration is valid")
			return err
		},
	}
}
