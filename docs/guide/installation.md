---
title: Installation
order: 1
---

# Installation

ralph is a single program. You install it from a GitHub release with a script, and an installed copy
[updates itself](operating/updating.md).

## What you need

On the machine you install on:

| System | Processor | Script | Tools the script uses |
|---|---|---|---|
| Linux, macOS | amd64, arm64 | `install.sh` | `curl` or `wget`, `tar`, and `sha256sum` or `shasum` |
| Windows | amd64, arm64 | `install.ps1` | PowerShell 5 or later |

The shell script stops on Windows shells such as MSYS and Cygwin and points you to `install.ps1`. On any other system or
processor, the scripts say it is unsupported and install nothing. ralph's automated tests do not run the PowerShell
script on Windows, so if it fails there, please report the error it prints.

To use ralph in a project you also need:

- git. Version 2.32 or newer is needed for the task trailer that ralph adds to its commits, which is on by default.
- Claude Code, with the `claude` command on your `PATH`.

## Install

On Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.ps1 | iex
```

The scripts come straight from the main branch of the repository; they are not part of a release. When one finishes, it
prints where it put ralph. Check that your shell finds it:

```sh
ralph version
```

Then set up each project you want to use it in: in the project's git repository, run `ralph init`, or ask Claude Code to
run it for you. [Claude Code](integrations/claude-code.md#set-up-a-project) lists what that writes, and the
[quick start](quick-start.md) takes a first piece of work through ralph.

### Where ralph goes

| System | Default directory |
|---|---|
| Linux and macOS | `$HOME/.local/bin` |
| Windows | `%LOCALAPPDATA%\Programs\ralph` |

The directory is created when it is missing.

The scripts never edit shell profiles or the Windows registry. When the directory is not on your `PATH`, they print the
command or line that adds it (`export PATH=...`, `fish_add_path` for fish, or a user-scope PowerShell command) and leave
the change to you. When a different `ralph` comes first on your `PATH`, the shell script tells you which one.

### What a script does

1. Finds the latest stable release, unless you named one. It asks for `<releases URL>/releases/latest` and takes the tag
   from where that redirects, without using the GitHub API. If there is no release tag there, it stops with an error
   naming the URL.
2. Downloads the archive for your platform and the release's `checksums.txt`.
3. Checks the archive's SHA-256 against that file. On a mismatch, or when the file has no line for the archive, it
   installs nothing.
4. Unpacks the program, writes it next to its destination under a temporary name, and moves it into place. An existing
   copy is replaced in one step, and a failure leaves it alone.
5. Prints where ralph was installed, and how to extend `PATH` if you need to.

## Script options

| `install.sh` | `install.ps1` | Environment variable | Meaning |
|---|---|---|---|
| `--version <tag>` | `-Version` | `RALPH_VERSION` | Install this release instead of the latest. |
| `--dir <dir>` | `-InstallDir` | `RALPH_INSTALL_DIR` | Install into this directory. |
| | | `RALPH_RELEASES_URL` | Where the releases are (default `https://github.com/bengearig/ralph`). |

An option wins over its variable. `RALPH_RELEASES_URL` is for mirrors and tests that serve the same paths
(`/releases/latest` and `/releases/download/<tag>/<asset>`) from somewhere else; an ordinary install does not need it,
and `ralph update` does not read it.

`install.sh` also accepts `--help`. It exits `0` on success, `1` on failure, and `2` on a usage error, such as an
unknown option or a version that is not a release tag.

### Passing options to a piped script

When piping the shell script from `curl`, put the options after `sh -s --`:

```sh
curl -fsSL https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.sh | sh -s -- --dir "$HOME/bin"
```

A script piped to `iex` cannot take parameters, so set the variables first:

```powershell
$env:RALPH_INSTALL_DIR = 'C:\tools\ralph'
irm https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.ps1 | iex
```

Or download it and run the file with parameters:

```powershell
irm https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.ps1 -OutFile install.ps1
./install.ps1 -Version v1.2.3 -InstallDir C:\tools\ralph
```

## A particular version or a pre-release

A version is a release tag such as `v1.2.3`; a suffix, as in `v1.2.3-rc.1`, marks a pre-release. Looking up the latest
release skips pre-releases, so you install one only by naming its tag. The same goes for an older release:

```sh
curl -fsSL https://raw.githubusercontent.com/bengearig/ralph/main/scripts/install.sh | sh -s -- --version v1.2.3-rc.1
```

[Releasing](../releasing.md) describes the files that make up a release.

## Uninstalling

Delete the program: `rm ~/.local/bin/ralph` on Linux and macOS, or `ralph.exe` from the install directory on Windows. If
you chose another directory, delete it from there. On Windows, an update may also have left `ralph.exe.old` beside it.

The install scripts changed nothing else, apart from any `PATH` entry you added yourself. Your projects keep their ralph
data and integration files.
