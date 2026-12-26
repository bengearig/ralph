# ralph

ralph is a planning store and loop runner for AI coding agents. It keeps your project's plan in a database, serves it to
Claude Code, and works through the tasks one at a time, each in a fresh agent session.

It follows the RALPH method: **R**eceive instructions, **A**rticulate a solution, **L**oop, **P**ull request,
**H**uman review. The [manifesto](MANIFESTO.md) says why.

## Requirements

- git.
- Claude Code, the agent harness ralph drives, with the `claude` command on your `PATH`.
- For semantic search, Ollama (<https://ollama.com>) with the `nomic-embed-text` model. To do without it, set
  `embeddings.provider` to `none` and search is by keyword.
- To open pull requests, `pr.provider` set to `github` or `bitbucket_cloud`, and its token in the environment:
  `RALPH_GITHUB_TOKEN` for GitHub; `RALPH_BITBUCKET_TOKEN` for Bitbucket Cloud, with your account email in
  `RALPH_BITBUCKET_EMAIL`.

Settings go in `.ralph/config.yaml`, which `ralph init` creates in your project.

## Install

On Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.ps1 | iex
```

Run `ralph update` to update an installed copy. The [installation page](docs/guide/installation.md) covers the options.

## Quickstart

Start in a git repository that has a `main` branch with at least one commit, and an `origin` remote that has it.

1. In a shell, set up the project:

   ```sh
   ralph init
   ```

   Commit the files it wrote, because the loop needs a clean working tree. Then open Claude Code in the project with
   `claude`, and approve the `ralph` MCP server when asked.

2. In Claude Code, plan the work. ralph records your instructions and splits them into milestones and tasks:

   ```
   /ralph:receive <what you want built>
   ```

3. In Claude Code, work out the details of each task until it is ready to run:

   ```
   /ralph:articulate M-1
   ```

4. In a shell, let the loop work through the milestone's tasks on a branch of its own:

   ```sh
   ralph loop --milestone M-1
   ```

5. In a shell, open the pull request:

   ```sh
   ralph pr create --milestone M-1
   ```

6. A person reviews and merges it on the hosting service. Then run `ralph sync` in a shell to bring the merge into your
   local `main`. Without a hosting service, skip the pull request and, after your review, merge locally with
   `ralph milestone merge M-1`.

For a small, self-contained fix, `/ralph:receive` can record a one-off task instead, with no initiative or milestone. Run
it in a shell with `ralph loop --task T-n`, using the task's ID.

## Documentation

- [User guide](docs/guide/README.md)
- [Architecture](docs/architecture.md)
- [Diagrams](docs/diagrams/)

## License

ralph is released under the [MIT License](LICENSE).
