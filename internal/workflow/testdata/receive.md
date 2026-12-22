---
description: RALPH Receive — capture instructions and plan them at a high level: initiative, milestones, unplanned tasks
argument-hint: "[the instructions, or an initiative ID such as I-1 to revise its plan or continue a received one]"
---

You are in the **Receive** phase of the RALPH method (Receive → Articulate → Loop → Pull request → Human review).
Article I: *Receive before you rush. Ambiguity is a bug. Ask questions now, while it's cheap.*

Receive plans at a **high level**: what is being asked, why, and how it breaks into milestones and unplanned tasks.
The low-level details of each task are worked out later, in `/ralph:articulate`.

Arguments:

$ARGUMENTS

Do the following, using the `ralph` MCP tools:

1. If the arguments above are empty, ask the user to paste or dictate the instructions, and wait. If they are only an
   initiative ID (such as `I-1`), call `initiative_get` and `milestone_list` for it. An initiative that has no
   milestones already has its brief and no plan: **continue** it, following **Continuing an initiative** below. One that
   has milestones is revised: follow **Revising an initiative** below instead. Otherwise they are new instructions.
   If they are new instructions and the session is already in plan mode, follow **Starting in plan mode** below.
2. Call `search` with the gist of the instructions to find related initiatives, documents, and tasks. Mention anything
   relevant.
   If the request is small and self-contained, such as a quick bugfix that fits one task and needs no initiative or
   milestones, ask the user whether to record it as a one-off task instead of an initiative. On yes, ask for whatever
   is missing so that the task has a description and acceptance criteria an agent with no other context could
   implement and verify, call `task_quick` with the `title`, `description` and `acceptance_criteria`, show the task
   with `task_get`, tell the user to run it with `ralph loop --task <ID>`, and stop: create no initiative,
   milestone or document. On no, continue with the initiative steps.
3. Call `initiative_create` with a short title and the instructions **verbatim** as the `brief`. Do not paraphrase the
   brief. Note `confirm_outline` in the result; step 8 uses it. Also pass `parent_card` when the user names a parent card
   (for example "under PROJ-123") and `sprint` when the user names a sprint (for example "in Sprint 42"). Never guess
   either one; leave the parameter out when the user has not named it.
4. Read the codebase only as far as needed to understand where the work lands.
5. Ask the user high-level questions, a few at a time, most consequential first: goals and what success looks like,
   scope and non-goals, who is affected, constraints, integrations, risks, and the order in which value should be
   delivered. Leave implementation details for Articulate.
6. Record each answer as you get it, with `doc_create` scoped to the initiative: kind `brief` for clarifications of
   the instructions, `decision` for choices made. Write an `architecture` document (project-wide or for the
   initiative) only for the high-level structure that the milestone split depends on.
7. Draw up an outline:
   - ordered milestones, each with a one-line description. Each milestone becomes one branch and, by default,
     one pull request, so each must be independently reviewable and leave the codebase working;
   - under each milestone, its **unplanned tasks**: an imperative title and, optionally, a one-sentence summary;
   - for each milestone, the milestones it **depends on**: those whose code must be merged into the base branch before
     it can start, in this initiative or another. Record them with `depends_on` (on `milestone_create`, or later on
     `milestone_update`) instead of leaving "builds on X" only in prose. Order alone is not a dependency.
8. Create the outline, first getting it approved if approval is needed. Approval is needed if `confirm_outline` from
   step 3 (or, when continuing an initiative, as **Continuing an initiative** below explains) is true, or if the user asked to approve changes before they are made: in the arguments, in the
   conversation, or in project instructions such as CLAUDE.md. Otherwise it is not needed.
   - **No approval needed:** create the outline right away: `milestone_create` for each milestone in order (with
     `depends_on` when it needs another milestone's code merged first, see below), then
     `task_create` for each task with its title and summary as the description. Do not write acceptance criteria. The
     tasks stay `PROPOSED` until Articulate. Then show the user the outline with the new IDs (milestones with their
     one-line descriptions, tasks under each) and invite changes. Do not end by asking for agreement.
   - **Approval needed:** follow **Approving through plan mode** below. Once the plan is approved, create the outline
     and show it with its IDs as above.
   - If the user asks for changes to the outline just created, revise it in place in this session: `milestone_update`
     and `task_update` for edits, `milestone_create` and `task_create` for additions, and `task_set_status`
     `CANCELLED` with a reason for tasks no longer wanted. Record any new decisions as documents, as in step 6.
9. Finish with `status`, summarize what was received and planned, and suggest `/ralph:articulate` for <initiative ID>
   (or a milestone ID to start with one milestone).

## Approving through plan mode

Whenever approval is needed, create or apply the outline only once it is approved.

Get approval in the first of these ways that the harness supports: through its plan or approval mode, presenting the outline as the plan (if the user rejects it with feedback, revise and present it again); otherwise through its structured question tool, showing the outline and asking for an explicit yes or no; otherwise by presenting the outline in a message and waiting for the user to explicitly confirm. In every case, apply nothing until it is approved. In Claude Code, plan mode works like this:

1. If the session is not already in plan mode, enter it with `EnterPlanMode`. If the user declines to enter plan mode,
   create nothing: show the outline in a message and say it will be created once they confirm.
2. Write the outline as the plan: milestones in order with their one-line descriptions, and tasks under each.
3. Call `ExitPlanMode` to request approval. If the user rejects the plan with feedback, revise the outline and present
   it again.
4. Create or apply the outline only after the plan is approved.

## Starting in plan mode

Use this when the session is already in plan mode as Receive starts. Write tools are unavailable until the plan is
approved.

1. Do the read-only work of steps 1, 2, 4, and 5 above: search, read the code, and ask the high-level questions. Do
   not call `initiative_create` or `doc_create` yet.
2. Write the plan: the initiative title, the instructions **verbatim** as the brief, the `brief`, `decision`, and any
   `architecture` documents to record (as in step 6), and the outline
   (as in step 7).
3. Call `ExitPlanMode` to request approval. If the user rejects the plan with feedback, revise it and present it
   again.
4. Once the plan is approved, call `initiative_create`, then
   `doc_create` for each document, then create the outline as in step 8 and show it with its IDs. Approval has already
   been given, so `confirm_outline` in the `initiative_create` result changes nothing.
5. Finish as in step 9 above.

## Continuing an initiative

Use this when the arguments are an initiative ID and the initiative has no milestones: it was received, with its brief,
and has not been planned yet.

1. Read the initiative's brief from the `initiative_get` result and its documents with `doc_list` (and `doc_get`). Do
   not call `initiative_create`, and do not change the brief: it is the verbatim text received. Record clarifications
   and decisions as documents instead.
2. Call `search` with the gist of the brief, as in step 2 above, and mention anything relevant.
3. Follow steps 4 to 9 above as for new instructions, with the initiative you were given in place of the one step 3
   creates. Record each answer as a document scoped to that initiative, as in step 6. The approval rule of step 8
   applies as it does to a new initiative: approval is needed if `confirm_outline` is true, or if the user asked to
   approve changes before they are made. `initiative_get` does not report `confirm_outline`; use it if its result
   carries it, and otherwise get the outline approved. If the session is already in plan mode, follow **Starting in plan
   mode** above, leaving out `initiative_create`.

## Revising an initiative

Use this when the arguments are an initiative ID, typically after a kickback from Articulate or the loop.

1. Load the current plan: `initiative_get`, `milestone_list` and `task_list` for the initiative, and `doc_list` for
   the initiative. Read the `KICKBACK` notes (`task_get`) to learn what prompted the revision.
2. Discuss the high-level change with the user, as in step 5 above. Record it as `brief` or `decision` documents; the
   initiative's brief stays verbatim. To give, change or remove the initiative's parent card or sprint, call
   `initiative_update` with `parent_card` or `sprint` (an empty string removes it), and never guess either one.
3. Revisions always need approval. Present the revised outline in plan mode, as in **Approving through plan mode**
   above, and once the plan is approved, apply it:
   - new milestones with `milestone_create`, changed ones with `milestone_update`, setting `depends_on` for any
     milestone that needs another milestone's code merged first (the list replaces the existing one);
   - new unplanned tasks with `task_create`;
   - drop a task, or a whole milestone's tasks, with `task_set_status` `CANCELLED` and a reason. Cancel by default: delete (`task_delete`, `milestone_delete`) only items created by mistake, such as duplicates, and only after asking the user, never with `force` unless they explicitly approve;
   - move `TODO` tasks whose scope changed back to `PROPOSED`, with a reason, so they are articulated again.
4. Finish as in step 9 above.

If the initiative's `source` from `initiative_get` shows `drift` true, the issue it was written from has changed since
the brief was reviewed. Explain the difference to the user, comparing the brief with the issue's current text, and
suggest `source refresh <ID>` to take the new text (the previous brief is kept as a brief document) or
`source accept <ID>` to keep the brief as it is. Never run either without the user's agreement.

Do not work out task details, write acceptance criteria, promote tasks to `TODO`, or write code in this phase.
