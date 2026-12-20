// Command parity inventories a cobra CLI and compares two inventories; it is
// a developer tool for the parity audit and is not shipped.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
)

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Environ())
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, environ []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: parity cli|shape|mcp|install|config|diff [flags]")
		return 2
	}
	var err error
	switch args[0] {
	case "cli":
		err = runCLI(ctx, args[1:], stderr, environ)
	case "shape":
		err = runShape(ctx, args[1:], stderr, environ)
	case "mcp":
		err = runMCP(ctx, args[1:], stderr, environ)
	case "install":
		err = runInstall(ctx, args[1:], stderr, environ)
	case "config":
		err = runConfig(ctx, args[1:], stderr, environ)
	case "diff":
		err = runDiff(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "parity: unknown command %q (want cli, shape, mcp, install, config or diff)\n", args[0])
		return 2
	}
	var usage usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usage):
		_, _ = fmt.Fprintf(stderr, "parity: %v\n", err)
		return 2
	default:
		_, _ = fmt.Fprintf(stderr, "parity: %v\n", err)
		return 1
	}
}

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("parity "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func runCLI(ctx context.Context, args []string, stderr io.Writer, environ []string) error {
	fs := newFlagSet("cli", stderr)
	binary := fs.String("binary", "", "path of the binary to inventory")
	out := fs.String("out", "", "file to write the JSON inventory to")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *binary == "" || *out == "" || fs.NArg() > 0 {
		return usageError{"cli needs --binary and --out"}
	}
	inv, err := collectInventory(ctx, *binary, environ)
	if err != nil {
		return err
	}
	return writeInventory(*out, inv)
}

func runDiff(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("diff", stderr)
	poc := fs.String("poc", "", "inventory of the proof of concept")
	next := fs.String("new", "", "inventory of the new build")
	pocShape := fs.String("poc-shape", "", "JSON shape inventory of the proof of concept")
	newShape := fs.String("new-shape", "", "JSON shape inventory of the new build")
	pocMCP := fs.String("poc-mcp", "", "MCP inventory of the proof of concept")
	newMCP := fs.String("new-mcp", "", "MCP inventory of the new build")
	pocInstall := fs.String("poc-install", "", "install inventory of the proof of concept")
	newInstall := fs.String("new-install", "", "install inventory of the new build")
	pocConfig := fs.String("poc-config", "", "config inventory of the proof of concept")
	newConfig := fs.String("new-config", "", "config inventory of the new build")
	mapFile := fs.String("map", "", "JSON file of intentional renames")
	final := fs.Bool("final", false, "require every gap row to cite a task")
	var checks stringList
	fs.Var(&checks, "check", "Markdown file to verify against the rows (repeatable)")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	checks = append(checks, fs.Args()...)
	if (*poc == "") != (*next == "") || (*pocShape == "") != (*newShape == "") ||
		(*pocMCP == "") != (*newMCP == "") || (*pocInstall == "") != (*newInstall == "") || (*pocConfig == "") != (*newConfig == "") {
		return usageError{"diff needs --poc with --new, --poc-shape with --new-shape, --poc-mcp with --new-mcp, --poc-install with --new-install, and --poc-config with --new-config"}
	}
	if *poc == "" && *pocShape == "" && *pocMCP == "" && *pocInstall == "" && *pocConfig == "" {
		return usageError{"diff needs --poc and --new, --poc-shape and --new-shape, --poc-mcp and --new-mcp, --poc-install and --new-install, or --poc-config and --new-config"}
	}
	if len(checks) == 0 && (*final || fs.NArg() > 0) {
		return usageError{"--final and extra files need --check"}
	}

	renames, err := loadRenameMap(*mapFile)
	if err != nil {
		return err
	}
	var rows []row
	if *poc != "" {
		pi, err := readInventory(*poc)
		if err != nil {
			return err
		}
		ni, err := readInventory(*next)
		if err != nil {
			return err
		}
		rows = append(rows, diffInventories(pi, ni, renames)...)
	}
	if *pocShape != "" {
		ps, err := readShapes(*pocShape)
		if err != nil {
			return err
		}
		ns, err := readShapes(*newShape)
		if err != nil {
			return err
		}
		rows = append(rows, diffShapes(ps, ns, renames)...)
	}
	if *pocMCP != "" {
		pm, err := readMCP(*pocMCP)
		if err != nil {
			return err
		}
		nm, err := readMCP(*newMCP)
		if err != nil {
			return err
		}
		rows = append(rows, diffMCP(pm, nm, renames)...)
	}
	if *pocInstall != "" {
		pi, err := readInstall(*pocInstall)
		if err != nil {
			return err
		}
		ni, err := readInstall(*newInstall)
		if err != nil {
			return err
		}
		rows = append(rows, diffInstall(pi, ni)...)
	}
	if *pocConfig != "" {
		pc, err := readConfig(*pocConfig)
		if err != nil {
			return err
		}
		nc, err := readConfig(*newConfig)
		if err != nil {
			return err
		}
		rows = append(rows, diffConfig(pc, nc, renames)...)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	if len(checks) == 0 {
		return writeRows(stdout, rows)
	}

	docs := make(map[string]string, len(checks))
	for _, f := range checks {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		docs[f] = string(data)
	}
	problems := checkDocuments(rows, docs, *final)
	for _, p := range problems {
		_, _ = fmt.Fprintln(stderr, p)
	}
	if len(problems) > 0 {
		return errors.New("the documents do not account for every row")
	}
	return nil
}
