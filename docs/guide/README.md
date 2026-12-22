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

## Reading order

Start by installing ralph and taking one small piece of work through the method. Then read about the concepts behind
it, and after that pick whichever topic you need. Sections are linked here as the guide grows, and a page
about something still to come says so.

- [Installation](installation.md)
- [Quick start](quick-start.md)
- [Concepts](concepts.md)
- [Journeys](journeys/README.md)
- [How ralph works](systems/README.md)
- [Integrations](integrations/README.md)
- [Operating ralph](operating/README.md)
- [Configuration](configuration/README.md)
- [Reference](reference/README.md)
