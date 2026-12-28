---
title: ralph doctor
order: 6
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph doctor

The [global flags](README.md#global-flags) apply here too.

Check this checkout and say how to fix what is wrong

```text
ralph doctor [flags]
```

Checks that there is a project directory and that its configuration loads, and
checks git: that its version is recent enough, that the project is in a work
tree and that it knows who commits.

Every check is listed with its status (ok, warning, failure or skipped), and
each problem with how to fix it. A check whose prerequisite failed is skipped.
It changes nothing.

Exit status:

```text
0  no check failed; warnings alone do not fail
1  the checks could not be run or the report could not be written
3  a check failed
```
