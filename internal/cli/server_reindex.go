package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// reindexReport is what was queued for one project.
type reindexReport struct {
	Project string `json:"project"`
	service.QueueReport
}

func (b *builder) serverReindexCommand() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "reindex [project-slug]",
		Short: "Rebuild the search index and queue its text for embedding",
		Long: `Rewrites the search chunks of one project, or of every project with --all,
archived ones included, and queues everything that is searched for the processor
of "` + names.Binary + ` serve" to embed. It embeds nothing itself. Run it after changing the
embedding model or the chunking settings.

With embeddings.provider none it rebuilds the chunks and queues nothing. Run it
with the settings "` + names.Binary + ` serve" runs with.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return fmt.Errorf("%w: give either a project slug or --all", domain.ErrInvalid)
			}
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				var projects []domain.Project
				if all {
					var err error
					if projects, err = a.st.ListProjects(ctx); err != nil {
						return err
					}
				} else {
					p, err := a.FindProject(ctx, args[0])
					if err != nil {
						return err
					}
					projects = []domain.Project{p}
				}
				return a.reindex(ctx, projects)
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "reindex every project")
	return cmd
}

func (a adminRun) reindex(ctx context.Context, projects []domain.Project) error {
	services := appservice.NewFactory(a.st, a.cfg, a.log, a.vertexOptions...)
	reports := make([]reindexReport, 0, len(projects))
	for _, p := range projects {
		svc, err := services.Service(p.ID, domain.Principal{})
		if err != nil {
			return err
		}
		rep, err := svc.QueueReindex(ctx)
		if err != nil {
			return fmt.Errorf("reindexing project %q: %w", p.Slug, err)
		}
		reports = append(reports, reindexReport{Project: p.Slug, QueueReport: rep})
	}
	if services.Index().Embedder == nil {
		if _, err := fmt.Fprintf(a.rt.Err, "embeddings are off (%s is none); nothing is queued\n", embeddingsProviderSetting); err != nil {
			return err
		}
	}
	return a.write(reports, func(w io.Writer) error {
		rows := make([][]string, len(reports))
		for i, r := range reports {
			rows[i] = []string{r.Project, strconv.Itoa(r.Rechunked), strconv.Itoa(r.Queued)}
		}
		return writeTable(w, []string{"PROJECT", "RECHUNKED", "QUEUED"}, rows)
	})
}
