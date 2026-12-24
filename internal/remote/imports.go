package remote

import (
	"context"
	"net/url"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

type importFileBody struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// importFiles is never nil, as the server requires the list.
func importFiles(files []service.ImportFile) []importFileBody {
	out := make([]importFileBody, len(files))
	for i, f := range files {
		out[i] = importFileBody(f)
	}
	return out
}

// report calls progress, which one request cannot do as each file is handled,
// before the first file or for all of them.
func report(progress service.ImportProgress, files []service.ImportFile, done bool) {
	if progress == nil {
		return
	}
	if !done {
		progress(0, len(files), "")
		return
	}
	for i, f := range files {
		progress(i+1, len(files), f.Path)
	}
}

// QueueImports queues the files for integration, in one request.
func (c *Client) QueueImports(ctx context.Context, files []service.ImportFile, progress service.ImportProgress) ([]service.ImportOutcome, error) {
	report(progress, files, false)
	out, err := post[struct {
		Queued []service.ImportOutcome `json:"queued"`
	}](ctx, c, "/imports", struct {
		Files []importFileBody `json:"files"`
	}{importFiles(files)})
	if err != nil {
		return nil, err
	}
	report(progress, files, true)
	return out.Queued, nil
}

// ImportAsNew imports each file as a new document, in one request. The errors
// behind failed outcomes stay on the server.
func (c *Client) ImportAsNew(ctx context.Context, files []service.ImportFile, opts service.AsNewOptions) ([]service.AsNewOutcome, error) {
	// The server would take an empty kind as its default.
	if _, err := domain.ParseDocKind(string(opts.Kind)); err != nil {
		return nil, err
	}
	report(opts.Progress, files, false)
	out, err := post[struct {
		Imported []service.AsNewOutcome `json:"imported"`
	}](ctx, c, "/imports/as-new", struct {
		Files        []importFileBody `json:"files"`
		Kind         domain.DocKind   `json:"kind"`
		InitiativeID int64            `json:"initiative_id,omitempty"`
		Again        bool             `json:"again,omitempty"`
	}{importFiles(files), opts.Kind, opts.InitiativeID, opts.Again})
	if err != nil {
		return nil, err
	}
	report(opts.Progress, files, true)
	return out.Imported, nil
}

// ListImports returns the import records of the statuses, or all.
func (c *Client) ListImports(ctx context.Context, statuses []domain.ImportStatus) ([]service.ImportView, error) {
	q := url.Values{}
	for _, s := range statuses {
		q.Add("statuses", string(s))
	}
	return listAll[service.ImportView](ctx, c, "/imports", q)
}

// GetImport returns an import record with its content.
func (c *Client) GetImport(ctx context.Context, path string) (service.ImportView, error) {
	var v service.ImportView
	if err := c.get(ctx, "/imports/record", url.Values{"path": {path}}, &v); err != nil {
		return service.ImportView{}, err
	}
	return v, nil
}

type importLinkBody struct {
	Document string                `json:"document"`
	Relation domain.ImportRelation `json:"relation"`
}

// ResolveImport records what became of an import.
func (c *Client) ResolveImport(ctx context.Context, path string, status domain.ImportStatus, note string, links []service.ImportLinkInput) (service.ImportView, error) {
	sent := make([]importLinkBody, len(links))
	for i, l := range links {
		sent[i] = importLinkBody(l)
	}
	return post[service.ImportView](ctx, c, "/imports/resolve", struct {
		Path   string              `json:"path"`
		Status domain.ImportStatus `json:"status"`
		Note   string              `json:"note,omitempty"`
		Links  []importLinkBody    `json:"links,omitempty"`
	}{path, status, note, sent})
}

// ImportTask creates a task brought in from outside.
func (c *Client) ImportTask(ctx context.Context, in service.ImportTaskInput) (service.TaskView, error) {
	if err := c.loopScope.RefuseTask(in.MilestoneID); err != nil {
		return service.TaskView{}, err
	}
	return post[service.TaskView](ctx, c, "/imports/tasks", struct {
		MilestoneID        int64         `json:"milestone_id"`
		Title              string        `json:"title"`
		Description        string        `json:"description,omitempty"`
		AcceptanceCriteria string        `json:"acceptance_criteria,omitempty"`
		Status             domain.Status `json:"status"`
		Reason             string        `json:"reason"`
		Source             string        `json:"source,omitempty"`
		Position           int           `json:"position,omitempty"`
	}{in.MilestoneID, in.Title, in.Description, in.AcceptanceCriteria, in.Status, in.Reason, in.Source, in.Position})
}
