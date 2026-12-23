package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
)

const defaultWebhookDeliveryLimit = 20

func (b *builder) webhookCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "webhook",
		Short: "Manage the webhooks that receive the project's events",
	}
	cmd.AddCommand(
		b.webhookAddCommand(), b.webhookListCommand(), b.webhookRemoveCommand(),
		b.webhookSetActiveCommand("enable", "Turn a webhook on", true),
		b.webhookSetActiveCommand("disable", "Turn a webhook off", false),
		b.webhookDeliveriesCommand(), b.webhookTestCommand(),
	)
	return cmd
}

func (b *builder) webhookAddCommand() *cobra.Command {
	var secretEnv string
	var events []string
	cmd := &cobra.Command{
		Use:   "add <name> <url>",
		Short: "Add a webhook",
		Long: "Add a webhook that receives the project's events as signed HTTP requests. " +
			"Without --event it receives every event type. The signing secret is read from the " +
			"environment variable named by --secret-env when an event is delivered.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.svc.AddWebhook(ctx, service.AddWebhookInput{
					Name: args[0], URL: args[1], SecretEnv: secretEnv, EventTypes: events,
				})
				if err != nil {
					return err
				}
				if err := a.writeWebhook(v); err != nil {
					return err
				}
				if secret, ok := a.lookupEnv(v.SecretEnv); !ok || secret == "" {
					_, err = fmt.Fprintf(a.rt.Err, "warning: environment variable %s is not set; deliveries will fail until it is set\n", v.SecretEnv)
				}
				return err
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&secretEnv, "secret-env", "", "name of the environment variable that holds the signing secret (required)")
	f.StringArrayVar(&events, "event", nil, "event type to send, such as task.created; repeat for several (default: all)")
	_ = cmd.MarkFlagRequired("secret-env")
	return cmd
}

func (b *builder) webhookListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the webhooks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				views, err := a.svc.ListWebhooks(ctx)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, views)
				}
				return writeWebhookTable(a.rt.Out, views)
			})
		},
	}
}

func (b *builder) webhookRemoveCommand() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a webhook and its delivery history",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				name := args[0]
				if err := confirm(a.rt, "Remove webhook "+name+"?", yes); err != nil {
					return err
				}
				if err := a.svc.RemoveWebhook(ctx, name); err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, map[string]string{"name": name, "removed": name})
				}
				_, err := fmt.Fprintf(a.rt.Out, "Removed webhook %s\n", name)
				return err
			})
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}

func (b *builder) webhookSetActiveCommand(use, short string, active bool) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <name>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.svc.SetWebhookActive(ctx, args[0], active)
				if err != nil {
					return err
				}
				return a.writeWebhook(v)
			})
		},
	}
}

func (b *builder) webhookDeliveriesCommand() *cobra.Command {
	var failed bool
	var limit int
	cmd := &cobra.Command{
		Use:   "deliveries [name]",
		Short: "List the deliveries of the webhooks, newest first",
		Long:  "List what was sent to the webhooks and how it went, for one webhook or for all of them.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				var name string
				if len(args) == 1 {
					name = args[0]
				}
				views, err := a.svc.ListWebhookDeliveries(ctx, name, failed, limit)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, views)
				}
				if len(views) == 0 {
					_, err = fmt.Fprintln(a.rt.Out, "no deliveries")
					return err
				}
				for _, v := range views {
					if _, err := fmt.Fprintln(a.rt.Out, webhookDeliveryLine(v)); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&failed, "failed", false, "show only deliveries that failed")
	f.IntVar(&limit, "limit", defaultWebhookDeliveryLimit, "most deliveries to show")
	return cmd
}

func webhookDeliveryLine(v service.WebhookDeliveryView) string {
	attempts := strconv.Itoa(v.Attempts) + " attempt"
	if v.Attempts >= 2 {
		attempts += "s"
	}
	head := fmt.Sprintf("event %d %s -> %s: ", v.EventID, v.EventType, v.Webhook)
	if v.Delivered {
		return head + "delivered at " + v.DeliveredAt + ", " + attempts
	}
	line := head + "failed after " + attempts
	if v.LastStatus != 0 {
		line += ", HTTP " + strconv.Itoa(v.LastStatus)
	}
	if v.LastError != "" {
		line += ": " + v.LastError
	}
	return line
}

type webhookTestResult struct {
	Webhook string `json:"webhook"`
	OK      bool   `json:"ok"`
	Status  int    `json:"status"`
	Error   string `json:"error"`
}

func (b *builder) webhookTestCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "test <name>",
		Short: "Send a test ping to a webhook",
		Long: "Send a signed webhook.ping event to the webhook, even when it is disabled, and report the " +
			"response. Nothing is recorded in the delivery history.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				sub, err := a.svc.WebhookByName(ctx, args[0])
				if err != nil {
					return err
				}
				if err := a.svc.CheckProjectWritable(ctx); err != nil {
					return err
				}
				secret, _ := a.lookupEnv(sub.SecretEnv)
				if secret == "" {
					return fmt.Errorf("environment variable %s, the secret of webhook %s, is not set or is empty", sub.SecretEnv, sub.Name)
				}
				now := a.sender.Now().UTC()
				ping := event.Event{
					Type:      "webhook.ping",
					Version:   1,
					ProjectID: a.project.Project.ID,
					Payload:   []byte(`{"message":"ping from ralph"}`),
					CreatedAt: now,
				}
				res := a.sender.Send(ctx, sub, secret, ping, "ping-"+strconv.FormatInt(now.Unix(), 10))
				if a.json {
					out := webhookTestResult{Webhook: sub.Name, OK: res.Err == nil, Status: res.Status}
					if res.Err != nil {
						out.Error = res.Err.Error()
					}
					if err := writeJSON(a.rt.Out, out); err != nil {
						return err
					}
				} else if res.Err == nil {
					if _, err := fmt.Fprintf(a.rt.Out, "ok: HTTP %d\n", res.Status); err != nil {
						return err
					}
				}
				return res.Err
			})
		},
	}
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func webhookEvents(v service.WebhookView) string {
	if len(v.Events) == 0 {
		return "all"
	}
	return strings.Join(v.Events, ",")
}

func (a *app) writeWebhook(v service.WebhookView) error {
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return writeKeyValues(a.rt.Out, []keyValue{
		{"Name", v.Name}, {"URL", v.URL}, {"Events", webhookEvents(v)},
		{"Active", yesNo(v.Active)}, {"Secret env", v.SecretEnv}, {"Created", v.CreatedAt},
	})
}

func writeWebhookTable(w io.Writer, views []service.WebhookView) error {
	rows := make([][]string, len(views))
	for i, v := range views {
		rows[i] = []string{v.Name, v.URL, webhookEvents(v), yesNo(v.Active), v.SecretEnv}
	}
	return writeTable(w, []string{"NAME", "URL", "EVENTS", "ACTIVE", "SECRET_ENV"}, rows)
}
