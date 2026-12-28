package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// What remains to report of an iteration.
const (
	stepReadStatus   = "read_status"
	stepCommit       = "commit"
	stepRecordCommit = "record_commit"
	stepRecordHead   = "record_head"
)

// unreported is the result of an iteration that the server may not have.
type unreported struct {
	URL       string `json:"url"`
	Project   string `json:"project"`
	Milestone string `json:"milestone"`
	OneOff    bool   `json:"one_off,omitempty"`
	Task      string `json:"task"`
	Branch    string `json:"branch"`
	Commit    string `json:"commit,omitempty"`
	Head      string `json:"head,omitempty"`
	// Parent is the branch tip the task's commit goes on, and Tree what the
	// commit is to hold.
	Parent    string   `json:"parent,omitempty"`
	Tree      string   `json:"tree,omitempty"`
	Remaining []string `json:"remaining"`
}

type unreportedFile struct {
	Entries []unreported `json:"entries"`
}

func (u *unreported) has(step string) bool { return slices.Contains(u.Remaining, step) }

func (u *unreported) add(steps ...string) {
	for _, s := range steps {
		if !u.has(s) {
			u.Remaining = append(u.Remaining, s)
		}
	}
}

func (u *unreported) drop(steps ...string) {
	u.Remaining = slices.DeleteFunc(u.Remaining, func(s string) bool { return slices.Contains(steps, s) })
}

func (u *unreported) same(o unreported) bool {
	return u.URL == o.URL && u.Project == o.Project && u.Milestone == o.Milestone && u.Task == o.Task
}

func (u *unreported) valid() bool {
	if _, err := domain.ParseID(domain.KindMilestone, u.Milestone); err != nil {
		return false
	}
	if _, err := domain.ParseID(domain.KindTask, u.Task); err != nil {
		return false
	}
	for _, hash := range []string{u.Commit, u.Head, u.Parent, u.Tree} {
		if domain.ValidCommit(hash) != nil {
			return false
		}
	}
	for _, s := range u.Remaining {
		switch s {
		case stepReadStatus, stepCommit:
			if u.Parent == "" || u.Tree == "" {
				return false
			}
		case stepRecordCommit:
			if u.Commit == "" && !u.has(stepCommit) {
				return false
			}
		case stepRecordHead:
			if u.Head == "" {
				return false
			}
		default:
			return false
		}
	}
	return u.Branch != "" && len(u.Remaining) > 0
}

// outbox is the file of a connected clone's unreported results. A nil outbox,
// that of a local project, keeps nothing.
type outbox struct {
	path, url, project string
}

func newOutbox(cfg *config.Config, projectDir string) *outbox {
	if cfg.Remote.URL == "" {
		return nil
	}
	return &outbox{
		path: filepath.Join(projectDir, names.ProjectDir, names.UnreportedFile),
		url:  cfg.Remote.URL, project: cfg.Remote.Project,
	}
}

func (o *outbox) entry(plan Plan, task string) *unreported {
	u := &unreported{
		Milestone: domain.FormatID(domain.KindMilestone, plan.MilestoneID),
		OneOff:    plan.OneOff, Task: task, Branch: plan.Branch,
	}
	if o != nil {
		u.URL, u.Project = o.url, o.project
	}
	return u
}

func (o *outbox) load() ([]unreported, error) {
	if o == nil {
		return nil, nil
	}
	data, err := os.ReadFile(o.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the unreported results: %w", err)
	}
	var file unreportedFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err = dec.Decode(&file)
	if err == nil {
		if _, rest := dec.Token(); rest != io.EOF {
			err = errors.New("there is more after the document")
		} else if len(file.Entries) == 0 || slices.ContainsFunc(file.Entries, func(u unreported) bool { return !u.valid() }) {
			err = errors.New("an entry is missing or incomplete")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s, which holds results not yet reported to the server, is corrupt: %w; repair it, or delete it once the commits on the milestone branches are accounted for",
			errs.ErrNeedsHuman, o.path, err)
	}
	return file.Entries, nil
}

// UnreportedResult is a task's result that the server may not have.
type UnreportedResult struct {
	Task, Milestone string
	OneOff          bool
	// Elsewhere marks a result for a server or project the clone is not
	// connected to, which a run refuses to report.
	Elsewhere bool
}

// Unreported reads the results a connected clone has still to report, changing
// nothing. A local project has none.
func Unreported(cfg *config.Config, projectDir string) ([]UnreportedResult, error) {
	box := newOutbox(cfg, projectDir)
	entries, err := box.load()
	if err != nil {
		return nil, err
	}
	var results []UnreportedResult
	for _, u := range entries {
		results = append(results, UnreportedResult{
			Task: u.Task, Milestone: u.Milestone, OneOff: u.OneOff,
			Elsewhere: u.URL != box.url || u.Project != box.project,
		})
	}
	return results, nil
}

// save replaces the entry of u's task, removing it when nothing remains.
func (o *outbox) save(u *unreported) error {
	if o == nil {
		return nil
	}
	entries, err := o.load()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(entries, u.same)
	switch {
	case len(u.Remaining) == 0:
		if i < 0 {
			return nil
		}
		entries = slices.Delete(entries, i, i+1)
	case i < 0:
		entries = append(entries, *u)
	default:
		entries[i] = *u
	}
	if len(entries) == 0 {
		if err := os.Remove(o.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing the unreported results: %w", err)
		}
		return nil
	}
	if err := o.write(entries); err != nil {
		return fmt.Errorf("writing the unreported results: %w", err)
	}
	return nil
}

func (o *outbox) write(entries []unreported) (err error) {
	data, err := json.MarshalIndent(unreportedFile{entries}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(o.path), 0o755); err != nil {
		return err
	}
	// CreateTemp makes the file with mode 0600.
	tmp, err := os.CreateTemp(filepath.Dir(o.path), names.UnreportedFile+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), o.path)
}

// keep saves u, reporting a failure on the feed: the server write that follows
// matters more than the copy.
func (r branchRun) keep(u *unreported) {
	if err := r.box.save(u); err != nil {
		r.feed.printf("! %v\n", err)
	}
}

// snapshot notes where the branch stands and what a commit made now would hold.
func (r branchRun) snapshot(ctx context.Context, u *unreported) error {
	parent, err := r.repo.RevParse(ctx, "HEAD")
	if err != nil {
		return err
	}
	tree, err := r.repo.WorkTree(ctx)
	if err != nil {
		return err
	}
	u.Parent, u.Tree, u.Head = parent, tree, parent
	return nil
}

// keepUnread keeps the changes of an ended session whose task's status cannot
// be read.
func (r branchRun) keepUnread(ctx context.Context, u *unreported) {
	if r.box == nil {
		return
	}
	err := r.snapshot(ctx, u)
	if err == nil {
		u.add(stepReadStatus, stepRecordHead)
		err = r.box.save(u)
	}
	if err != nil {
		r.feed.printf("! keeping the result of %s: %v\n", u.Task, err)
	}
}

// unsent words the end of a run whose result stays in the file because the
// server cannot be reached.
func (r branchRun) unsent(err error, u *unreported) error {
	if r.box == nil || len(u.Remaining) == 0 || !errors.Is(err, remote.ErrUnreachable) {
		return err
	}
	result := "the result of " + u.Task
	if u.Commit != "" {
		result += " (commit " + shortHash(u.Commit) + ")"
	}
	r.feed.printf("■ %s will be reported on the next run\n", result)
	return fmt.Errorf("%w; %s is kept in %s and will be reported on the next run: %s", err, result, r.box.path, r.rerun())
}

func (o *outbox) contradiction(u *unreported, format string, args ...any) error {
	at := "head " + shortHash(u.Head)
	switch {
	case u.Commit != "":
		at = "commit " + shortHash(u.Commit)
	case u.has(stepReadStatus) || u.has(stepCommit):
		at = "uncommitted changes on " + shortHash(u.Parent)
	}
	return fmt.Errorf("%w: the unreported result of %s (%s) cannot be reported: %s; it is kept in %s: resolve this, then remove its entry",
		errs.ErrNeedsHuman, u.Task, at, fmt.Sprintf(format, args...), o.path)
}

// refused words a write the server turned down for good as a contradiction.
func (o *outbox) refused(u *unreported, err error) error {
	if errors.Is(err, service.ErrArchived) || errors.Is(err, store.ErrNotFound) || errors.Is(err, domain.ErrInvalid) {
		return o.contradiction(u, "the server refused it: %v", err)
	}
	return err
}

// replay reports what earlier runs in this checkout could not.
func (r Runner) replay(ctx context.Context, box *outbox, repo git.Repo, current Plan, f feed) error {
	entries, err := box.load()
	if err != nil {
		return err
	}
	for _, u := range entries {
		br := branchRun{
			plan: Plan{Milestone: Ref{ID: u.Milestone}, OneOff: u.OneOff, Branch: u.Branch},
			repo: repo, svc: r.Service, cfg: r.Config, feed: f, box: box,
		}
		if err := r.report(ctx, &br, &u); err != nil {
			// The next run of any work replays, so name the one asked for.
			asked := br
			asked.plan = current
			return asked.unsent(err, &u)
		}
		if u.Commit != "" && u.Branch != current.Branch && pushes(r.Config) {
			if err := br.push(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// report brings the server up to date with u, completing br's plan on the way.
// What the server already has is not written again.
func (r Runner) report(ctx context.Context, br *branchRun, u *unreported) error {
	box := br.box
	if u.URL != box.url || u.Project != box.project {
		return box.contradiction(u, "it is for project %s at %s, which this clone is no longer connected to", u.Project, u.URL)
	}
	milestoneID, err := domain.ParseID(domain.KindMilestone, u.Milestone)
	if err != nil {
		return err
	}
	m, err := r.Service.WorkMilestone(ctx, milestoneID)
	if errors.Is(err, store.ErrNotFound) {
		return box.contradiction(u, "its milestone %s no longer exists", u.Milestone)
	}
	if err != nil {
		return err
	}
	claims, err := application.ForeignClaims(ctx, r.Service, r.Config, r.ProjectDir)
	if err != nil {
		return err
	}
	if c, ok := claims[milestoneID]; ok {
		return box.contradiction(u, "%s", application.ClaimReason(c))
	}
	work, err := r.Service.WorkOf(ctx, milestoneID)
	if err != nil {
		return err
	}
	br.plan.MilestoneID = milestoneID
	br.plan.Initiative, br.plan.Milestone = Ref(work.Initiative), Ref(work.Milestone)
	if m.Branch != u.Branch {
		return box.contradiction(u, "the branch recorded for %s is %q, not %s", work.DisplayID, m.Branch, u.Branch)
	}

	var task service.TaskView
	var taskID int64
	ofTask := u.has(stepReadStatus) || u.has(stepCommit) || u.has(stepRecordCommit) || u.Commit != ""
	if ofTask {
		if taskID, err = domain.ParseID(domain.KindTask, u.Task); err != nil {
			return err
		}
		task, err = r.Service.GetTask(ctx, taskID)
		if errors.Is(err, store.ErrNotFound) {
			return box.contradiction(u, "%s no longer exists", u.Task)
		}
		if err != nil {
			return err
		}
	}
	done := task.Status == string(domain.StatusDone)
	switch {
	case u.has(stepReadStatus):
		if task.Status == string(domain.StatusCancelled) {
			return box.contradiction(u, "%s is CANCELLED", u.Task)
		}
		u.drop(stepReadStatus)
		if done && r.Config.Loop.CommitPerTask {
			u.add(stepCommit, stepRecordCommit)
		}
	case ofTask && !done:
		return box.contradiction(u, "%s is %s, not DONE", u.Task, task.Status)
	}

	if u.has(stepCommit) {
		if err := br.commitKept(ctx, u, task); err != nil {
			return err
		}
	}
	if err := br.recordKeptCommit(ctx, u, taskID, task); err != nil {
		return err
	}
	if err := br.recordKeptHead(ctx, u, m.HeadCommit); err != nil {
		return err
	}
	if err := box.save(u); err != nil {
		return err
	}
	br.feed.printf("reported the kept result of %s\n", u.Task)
	return nil
}

// commitKept finds the commit of a task's changes, or makes it from exactly the
// changes the task left on the branch.
func (r branchRun) commitKept(ctx context.Context, u *unreported, task service.TaskView) error {
	ref := "refs/heads/" + u.Branch
	tip, err := r.repo.RevParse(ctx, ref)
	if err != nil {
		return r.box.contradiction(u, "branch %s cannot be read: %v", u.Branch, err)
	}
	before, err := r.repo.TreeOf(ctx, u.Parent)
	if err != nil {
		return r.box.contradiction(u, "commit %s cannot be read: %v", shortHash(u.Parent), err)
	}
	var hash string
	switch {
	case u.Tree == before:
		r.feed.printf("  no changes to commit for %s\n", u.Task)
	case tip != u.Parent:
		// An interrupted run may have committed without noting it.
		parent, perr := r.repo.RevParse(ctx, tip+"^")
		tree, terr := r.repo.TreeOf(ctx, tip)
		if perr != nil || terr != nil || parent != u.Parent || tree != u.Tree {
			return r.box.contradiction(u, "branch %s has moved since", u.Branch)
		}
		hash = tip
	default:
		if task.Commit != "" {
			return r.box.contradiction(u, "another commit, %s, is recorded for %s", shortHash(task.Commit), u.Task)
		}
		current, err := r.repo.CurrentBranch(ctx)
		if err != nil {
			return err
		}
		if current != u.Branch {
			return r.box.contradiction(u, "its changes are uncommitted and %s is not checked out", u.Branch)
		}
		tree, err := r.repo.WorkTree(ctx)
		if err != nil {
			return err
		}
		if tree != u.Tree {
			return r.box.contradiction(u, "the changes on %s are not as the task left them", u.Branch)
		}
		var msg string
		var committed bool
		if hash, msg, committed, err = r.commit(ctx, task); err != nil {
			return err
		}
		if committed {
			r.feed.printf("  committed %s %q\n", shortHash(hash), msg)
		}
	}
	u.drop(stepCommit)
	if hash == "" {
		u.drop(stepRecordCommit)
	} else {
		u.Commit, u.Head = hash, hash
		u.add(stepRecordCommit, stepRecordHead)
	}
	r.keep(u)
	return nil
}

func (r branchRun) recordKeptCommit(ctx context.Context, u *unreported, taskID int64, task service.TaskView) error {
	if u.Commit == "" {
		return nil
	}
	if task.Commit != u.Commit {
		if task.Commit != "" {
			return r.box.contradiction(u, "another commit, %s, is recorded for %s", shortHash(task.Commit), u.Task)
		}
		if !u.has(stepRecordCommit) {
			return r.box.contradiction(u, "the commit of %s is no longer recorded", u.Task)
		}
		if on, err := r.repo.IsAncestor(ctx, u.Commit, "refs/heads/"+u.Branch); err != nil || !on {
			return r.box.contradiction(u, "the commit is no longer on branch %s", u.Branch)
		}
		if err := r.svc.RecordTaskCommit(ctx, taskID, u.Commit); err != nil {
			return r.box.refused(u, err)
		}
	}
	u.drop(stepRecordCommit)
	r.keep(u)
	return nil
}

// recordKeptHead records u's head unless the server's is already as far along.
func (r branchRun) recordKeptHead(ctx context.Context, u *unreported, recorded string) error {
	if !u.has(stepRecordHead) {
		return nil
	}
	if recorded != u.Head && recorded != "" {
		known, err := r.repo.CommitExists(ctx, recorded)
		if err != nil {
			return err
		}
		if !known {
			// Another clone may have pushed it; a failure leaves it unknown.
			_ = r.repo.FetchBranch(ctx, r.cfg.Git.Remote, u.Branch)
			if known, err = r.repo.CommitExists(ctx, recorded); err != nil {
				return err
			}
		}
		var behind, ahead bool
		if known {
			if behind, err = r.repo.IsAncestor(ctx, recorded, u.Head); err != nil {
				return r.box.contradiction(u, "the head cannot be compared with the recorded one: %v", err)
			}
			if ahead, err = r.repo.IsAncestor(ctx, u.Head, recorded); err != nil {
				return r.box.contradiction(u, "the head cannot be compared with the recorded one: %v", err)
			}
		}
		if ahead {
			u.drop(stepRecordHead)
			return nil
		}
		if !behind {
			return r.box.contradiction(u, "another head, %s, is recorded", shortHash(recorded))
		}
	}
	if recorded != u.Head {
		if on, err := r.repo.IsAncestor(ctx, u.Head, "refs/heads/"+u.Branch); err != nil || !on {
			return r.box.contradiction(u, "the head is no longer on branch %s", u.Branch)
		}
		if err := r.svc.RecordMilestoneHead(ctx, r.plan.MilestoneID, u.Head); err != nil {
			return r.box.refused(u, err)
		}
	}
	u.drop(stepRecordHead)
	return nil
}
