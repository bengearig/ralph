package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/remote"
)

const (
	// annotationNotConnected marks a command that a connected clone refuses.
	annotationNotConnected = "ralph.not_in_connected_clone"
	// annotationAllowUnready marks a command that runs without a usable server
	// connection, to report the reason itself.
	annotationAllowUnready = "ralph.allow_unready_connection"
)

// connected reports whether the clone works on a hosted project.
func connected(cfg *config.Config) bool { return cfg.Remote.URL != "" }

// refuseInConnectedClone refuses a marked command before it does anything. A
// project or configuration that does not load is left for the command to report.
func (b *builder) refuseInConnectedClone(cmd *cobra.Command) error {
	if cmd.Annotations[annotationNotConnected] == "" {
		return nil
	}
	flagDir, err := cmd.Flags().GetString("project-dir")
	if err != nil {
		return err
	}
	root, err := findProjectDir(b.rt, flagDir)
	if err != nil {
		return nil
	}
	loaded, err := loadConfig(b.rt, root, cmd.Flags())
	if err != nil || !connected(loaded.Config) {
		return nil
	}
	return fmt.Errorf("%w: %s is not yet available in a connected clone", domain.ErrInvalid, cmd.CommandPath())
}

// useRemote makes the configured server's project the app's backend. It makes
// no request, and no client before this machine has approved the server.
func (a *app) useRemote() error {
	if a.rt.ConfigDir == nil {
		return errors.New("no user config directory to read the approval from")
	}
	configDir, err := a.rt.ConfigDir()
	if err != nil {
		return fmt.Errorf("locating user config directory: %w", err)
	}
	scope, err := loopScope(a.rt, a.projectDir, a.cfg)
	if err != nil {
		return err
	}
	key, err := remote.APIKey(a.cfg.Remote, remote.NewApprovals(configDir), a.lookupEnv)
	if err != nil {
		a.unready = err
		return nil
	}
	client, err := remote.New(remote.Options{
		URL: a.cfg.Remote.URL, Project: a.cfg.Remote.Project, Key: key, Version: a.buildVersion,
		Timeout: a.cfg.Remote.Timeout, LoopScope: scope,
	})
	if err != nil {
		a.unready = err
		return nil
	}
	claims := application.NewCloneClaims(a.projectDir, a.cfg, func(holder, host string) application.Claims {
		return client.Claims(holder, host)
	})
	a.backend = backend{application: client, implicit: client.WithImplicit(), cards: client, planFiles: client, claims: claims}
	return nil
}
