## RALPH workflow

This project follows the RALPH method: **R**eceive instructions → **A**rticulate a solution → **L**oop → **P**ull
request → **H**uman review. The plan lives in ralph's store, reached through the `{{.Server}}` MCP server (tools named
`{{.ToolPrefix}}*`), not in ad-hoc files.

- **Initiatives** (`I-n`) hold received instructions verbatim as their brief.
- **Documents** (`D-n`) hold architecture, design, decisions, and references, project-wide or per initiative.
- **Milestones** (`M-n`) are ordered groups of tasks; each becomes one branch and, by default, one pull request.
- `/{{.Namespace}}:receive` plans at a high level: the initiative, its milestones, and their unplanned tasks (`PROPOSED`, a
  title and maybe a summary). `/{{.Namespace}}:articulate` works out each task's details with the user and promotes it.
- When a milestone needs another milestone's code merged first, in this initiative or another, record it with
  `depends_on` on `milestone_create` or `milestone_update` instead of leaving "builds on X" only in prose. The loop and
  `{{.Binary}} pr create` refuse to run a milestone while a dependency is unmerged.
- **Tasks** (`T-n`) move `PROPOSED` → `TODO` → `IN_PROGRESS` → `DONE`. Only promote a task to `TODO` when its
  description and acceptance criteria let an agent with no other context implement and verify it.
- Kick work back instead of guessing: `BLOCKED` (with a reason) when stuck, `PROPOSED` when it needs
  re-articulation. Drop planned work with `CANCELLED`; delete only items created by mistake, and only with the user's
  agreement.
- After running or checking a loop, present its suggestions (`SUGGESTION` notes) and the reasons of any `BLOCKED` tasks
  to the person, and agree with them what to do. Do not turn a suggestion into work without their agreement.
- Search the store (`search`) before writing new documents or tasks.
- Archived initiatives and documents are hidden from lists, status, and search unless `include_archived` is set. An
  archived initiative, and everything under it, must be unarchived before it can be changed. Archiving an initiative that
  has documents requires a choice, the `promote` parameter of `initiative_archive` (document IDs, `all`, or `none`);
  promoted documents become project-wide and stay visible. A document can also be promoted on its own with
  `doc_promote`.

Slash commands: `/{{.Namespace}}:receive`, `/{{.Namespace}}:articulate`, `/{{.Namespace}}:status`, `/{{.Namespace}}:search`, `/{{.Namespace}}:import`, `/{{.Namespace}}:reconcile`. The loop
runs outside this session via `{{.Binary}} loop --milestone <ID>` or `{{.Binary}} loop --initiative <ID>`; a person merges a
finished milestone with `{{.Binary}} milestone merge`. For one pull request for a whole initiative instead,
`{{.Binary}} loop --initiative <ID> --merge` runs and merges its milestones into an initiative branch, and
`{{.Binary}} pr create --initiative <ID>` opens it.
