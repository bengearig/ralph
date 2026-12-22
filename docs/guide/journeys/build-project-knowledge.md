---
title: Build project knowledge
order: 7
---

# Build project knowledge

Three months into your recipe app, a session rounds ingredient quantities the way you rejected in spring. The reason was
only ever said in a chat. Every loop session starts fresh: it knows what is in your repository, the plan and ralph's
documents, and nothing you said elsewhere. The [knowledge base](../systems/knowledge-base.md) is how you make something
stick.

## Let planning record it

`/ralph:receive` and `/ralph:articulate` write your answers down as documents. Give reasons as you answer: "round eggs
up, because a recipe short of an egg fails" is worth more than "round up".

## Write down what comes up in between

When you settle something outside planning, say so while you remember:

```
Record a project-wide decision: ingredient quantities are rounded up, because a short quantity spoils a recipe.
```

The agent searches first, and updates an existing document rather than adding a second one. To check what ralph already
says:

```
/ralph:search how are quantities rounded
```

In a shell:

```sh
ralph search "rounding quantities"
ralph doc create "Rounding quantities" --kind decision --body "Round up: a short quantity spoils a recipe."
```

## Import what you write elsewhere

Meeting notes and design drafts often start as files. Make importing them a habit, at the end of the work that produced
them:

```
/ralph:import notes/sharing-design.md
```

Importing a file again after it changed queues it again, and the agent merges the changes into what it made before,
asking about anything that conflicts. An unchanged file is left alone, so naming a whole folder each time is safe:

```
/ralph:import notes
```

## Choose where it lives

**Decide** for each document: will later work need it? If so it belongs to the project. If it only matters to one
initiative, keep it there, and it disappears from view when you archive that initiative.

At the end of an initiative, keep what lasts as you [archive it](../systems/planning.md#archive):

```sh
ralph initiative archive <initiative ID> --promote <document ID>,<document ID>
```

## Keep it true

An outdated document misleads every later session. When a decision changes, ask the agent to update the document, or
archive it:

```sh
ralph doc list
ralph doc archive <document ID>
```

## When it goes differently

| What happens | Where to go |
|---|---|
| Search finds nothing you know is there | [Search finds nothing or fails](../operating/troubleshooting.md#search-finds-nothing-or-fails). |
| An import is left `deferred` | It holds an open contradiction. Run `/ralph:import` to settle it. |
| A new clone has no documents | [Share the plan](../systems/plan-sharing.md). |
