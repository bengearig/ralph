// Package doctor checks a ralph setup and reports each problem with its fix. A
// check only reads: it creates, migrates and delivers nothing.
package doctor

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// Status is the outcome of a check.
type Status string

// The statuses. A failure means ordinary commands or the loop cannot work; a
// warning means they work, degraded.
const (
	OK      Status = "ok"
	Warning Status = "warning"
	Failure Status = "failure"
	Skipped Status = "skipped"
)

// Check is one line of a report.
type Check struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Status  Status `json:"status"`
	Message string `json:"message"`
	// Fix is empty when the check is ok or skipped.
	Fix string `json:"fix"`
	// Project is a slug, set only on a server host.
	Project string `json:"project,omitempty"`
}

// Report is the outcome of a run.
type Report struct {
	Checks   []Check `json:"checks"`
	Failures int     `json:"failures"`
	Warnings int     `json:"warnings"`
}

// Finding is what a check found.
type Finding struct {
	Status  Status
	Message string
	Fix     string
}

func ok(message string) Finding { return Finding{Status: OK, Message: message} }

func warning(message, fix string) Finding {
	return Finding{Status: Warning, Message: message, Fix: fix}
}

func failure(message, fix string) Finding {
	return Finding{Status: Failure, Message: message, Fix: fix}
}

func skipped(message string) Finding { return Finding{Status: Skipped, Message: message} }

func needs(id string) Finding { return skipped("needs " + id) }

// Spec is a check to run.
type Spec struct {
	// ID is "group.name".
	ID      string
	Project string
	// Needs names checks listed earlier, of the same project or of none. The
	// check is skipped when one of them failed or was skipped.
	Needs []string
	Run   func(context.Context) Finding
}

// Run runs specs in order and reports them by group, the groups in the order
// they first appear. A problem is a finding; the error is only that of a
// cancelled ctx.
func Run(ctx context.Context, specs []Spec) (Report, error) {
	type key struct{ project, id string }
	usable := map[key]bool{}
	groups := map[string]int{}
	report := Report{Checks: []Check{}}
	for _, s := range specs {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		var f Finding
		blocked := slices.IndexFunc(s.Needs, func(id string) bool {
			u, ran := usable[key{s.Project, id}]
			if !ran {
				u = usable[key{"", id}]
			}
			return !u
		})
		if blocked >= 0 {
			f = needs(s.Needs[blocked])
		} else {
			f = s.Run(ctx)
		}
		// A check that ctx cut short found nothing about the setup.
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		usable[key{s.Project, s.ID}] = f.Status == OK || f.Status == Warning
		group, _, _ := strings.Cut(s.ID, ".")
		if _, seen := groups[group]; !seen {
			groups[group] = len(groups)
		}
		switch f.Status {
		case Failure:
			report.Failures++
		case Warning:
			report.Warnings++
		}
		report.Checks = append(report.Checks, Check{
			ID: s.ID, Group: group, Status: f.Status, Message: f.Message, Fix: f.Fix, Project: s.Project,
		})
	}
	slices.SortStableFunc(report.Checks, func(a, b Check) int { return cmp.Compare(groups[a.Group], groups[b.Group]) })
	return report, nil
}
