---
title: ralph user guide
order: 0
---

# ralph user guide

ralph is a command-line tool for planning work and having a coding agent carry it out. It follows the RALPH method:
receive instructions, articulate a solution, loop over the tasks, open a pull request, and have a person review it.
It keeps your project's plan in a database, serves that plan to Claude Code, and runs a loop that works one task at a
time in a fresh agent session, committing each task that gets done.

## Who this is for

This guide is for people using ralph on their own projects, and for those who operate it: installing, configuring and
updating it. For how ralph is built, see [Architecture](../architecture.md).

## Contents

A page about something still to come says so.

- [Installation](installation.md)
- [Quick start](quick-start.md)
- [Concepts](concepts.md)
- [Journeys](journeys/README.md)
- [How ralph works](systems/README.md)
- [Integrations](integrations/README.md)
- [Operating ralph](operating/README.md)
- [Configuration](configuration/README.md)
- [Reference](reference/README.md)

## Reading order

Pick the path that fits you. Each one is in the order to read it.

### New to ralph

Take one small piece of work through the method before you read the rules.

1. [Installation](installation.md)
2. [Quick start](quick-start.md)
3. [Concepts](concepts.md)
4. [Build a feature](journeys/build-a-feature.md) and [make a small fix](journeys/make-a-small-fix.md)
5. [Review the agent's work](journeys/review-agent-work.md)
6. [Recover when stuck](journeys/recover-when-stuck.md)

### A team

Read the path above first, then:

1. [Adopt a repository](journeys/adopt-a-repository.md)
2. [Work as a team](journeys/work-as-a-team.md) and [sharing a plan between clones](systems/plan-sharing.md)
3. [Build project knowledge](journeys/build-project-knowledge.md)
4. [Branches and pull requests](systems/pull-requests.md)
5. [Integrations](integrations/README.md) for the tools your team already uses

### An operator

For whoever installs, configures and looks after ralph.

1. [Installation](installation.md)
2. [Configuration](configuration/README.md)
3. [Control cost and permissions](journeys/control-cost-and-permissions.md)
4. [Look after your data](journeys/look-after-your-data.md)
5. [Run unattended](journeys/run-unattended.md)
6. [Events and processing](systems/events-and-processing.md)
7. [Updating](operating/updating.md), [checking a setup](operating/doctor.md) and
   [troubleshooting](operating/troubleshooting.md)
