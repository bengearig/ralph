---
title: Work as a team
order: 8
---

# Work as a team

A teammate, Sam, joins your recipe app. You have a plan in ralph, and Sam's clone of the repository knows nothing about
it: the database is on your machine and git does not track it. This journey gets you both working from one plan.

## Pick how to share

| Your situation | Use |
|---|---|
| Several people or machines, with a server you can run | [Clones connected to a hosted server](../operating/connected-clone.md): one plan that everyone reads and changes directly. |
| Several people or machines, without one | [The committed export](../systems/plan-sharing.md#share-through-git): text files of the plan that travel through git. |
| Your own checkouts side by side on one machine | [A shared database path](../systems/plan-sharing.md#share-a-database-path). |

**Decide:** you and Sam have no server, so it is the committed export, and the rest of this journey uses it. With a
[hosted server](../operating/hosted-server.md), [connect both clones](../operating/connected-clone.md) instead: there is
nothing to export or import, and a [claim](../operating/connected-clone.md#claims) keeps you from running the same
milestone at once.

## Publish the plan

Ask the agent to export the plan and commit it, or run:

```sh
ralph plan export
git add .ralph/plan
git commit -m "Add the plan"
git push
```

Commit ralph's [setup files](../integrations/claude-code.md#set-up-a-project) too, if you have not. Everyone who can read
the repository can read the plan, with its briefs, documents and task notes.

## Sam joins

Sam [installs ralph](../installation.md), clones the repository and loads the plan:

```sh
ralph plan rebuild
ralph index --rebuild
```

Then Sam starts `claude`, [approves the MCP server](../integrations/claude-code.md#approve-the-mcp-server) and asks
`/ralph:status`.

What belongs to one person stays out of the committed `.ralph/config.yaml`:

- **Secrets** are [environment variables](../configuration/README.md#secrets) that each of you sets.
- **Preferences**, such as the model you like, go in your
  [global file or environment](../configuration/README.md#config-files).
- **Webhooks** are kept in each database. Add one where you want it to be sent from.

## Work day to day

Start by taking in what the other did, and finish by publishing what you did:

```sh
git switch main
git pull
ralph plan import
```

```sh
ralph plan export
git add .ralph/plan
git commit -m "Update the plan"
git push
```

Import and export on the branch that holds the current plan, here `main`. A milestone's branch carries the plan files as
they were when it was made, and [ralph refuses them](../systems/plan-sharing.md#older-plan-files) once your clone has
seen newer ones. The loop never commits `.ralph`, so exporting after a run is up to you.

Task and milestone numbers can [differ between your clones](../systems/plan-sharing.md#display-ids). When you talk about
one, use its title.

## Agree who runs what

The [loop's lock](../systems/loop.md#the-lock) covers one database. Nothing stops you and Sam running the same milestone
at once, each in your own clone, and ending up with two branches of the same work. Agree who has which milestone before
you run it.

The one who ran a milestone opens its pull request. After it is merged, the same person runs `ralph sync`, then exports,
so that the other's plan shows it as merged.

## Pick up Sam's milestone

Sam is away, and their milestone is half done. Once they have pushed the branch and the plan:

```sh
git switch main
git pull
ralph plan import
git switch <the milestone's branch>
ralph loop --milestone <ID>
```

`ralph loop --milestone <ID> --dry-run` prints the branch's name.

**Switch to the branch before you run the loop.** The plan files do not say which commits a milestone has. In a clone
that has never had the branch checked out, the loop starts it afresh from the base branch, without Sam's commits.

When the run ends you are still on the milestone's branch. Switch back to `main` before you export.

The plan files do not say which commit did each task either, so `ralph pr create` refuses the milestone until your clone
has recorded them. [Reconcile](../systems/pull-requests.md#reconcile) does that from the commits on the branch:

```sh
ralph milestone reconcile <ID> --accept
```

## When it goes differently

| What happens | Where to go |
|---|---|
| Import reports a conflict | [Conflicts](../systems/plan-sharing.md#conflicts). |
| Export refuses | [When export refuses](../systems/plan-sharing.md#when-export-refuses). |
| You want to know whether you forgot to export | [Check the state](../systems/plan-sharing.md#check-the-state). |
| You both use Jira or a GitHub issue | What you import counts as an edit, so your clone sends it on too. See [events and processing](../systems/events-and-processing.md). |
