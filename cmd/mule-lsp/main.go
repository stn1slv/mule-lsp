// Command mule-lsp is a language server for Mule 4 applications.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/stn1slv/mule-lsp/internal/lsp"
	"github.com/stn1slv/mule-lsp/internal/project"
	"github.com/stn1slv/mule-lsp/internal/rules"
)

var version = "dev" // set by the linker

const usage = `usage:
  mule-lsp serve                answer an LSP client on stdin and stdout
  mule-lsp check [-project DIR] print the findings of an application as JSON
  mule-lsp version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "serve":
		return serve(stderr)
	case "check":
		return check(args[1:], stdout, stderr)
	case "version":
		_, _ = fmt.Fprintln(stdout, version)
		return 0
	default:
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
}

func serve(stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	if err := lsp.Serve(ctx, version, logger); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("server stopped", "error", err)
		return 1
	}
	return 0
}

// result is the JSON that mule_lint.py prints, with the list of the rules that
// this version checks.
type result struct {
	Check    string    `json:"check"`
	Status   string    `json:"status"`
	Complete bool      `json:"complete"`
	Rules    []string  `json:"rules"`
	Findings []finding `json:"findings"`
}

type finding struct {
	Check    string `json:"check"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	File     string `json:"file"`
	Line     *int   `json:"line"`
	Rule     string `json:"rule"`
}

func check(args []string, stdout, stderr io.Writer) int {
	const name = "mule-lsp"
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	folder := flags.String("project", ".", "the folder of the application")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	root, err := filepath.Abs(*folder)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	app, err := project.Load(root, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "no Mule application in %s: %v\n", root, err)
		return 2
	}
	found, complete := rules.Check(app)
	out := result{Check: name, Status: "clean", Complete: complete, Rules: rules.Names, Findings: []finding{}}
	for _, item := range found {
		if item.Severity == rules.Error {
			out.Status = "errors"
		}
		var line *int
		if item.Line > 0 {
			line = &item.Line
		}
		out.Findings = append(out.Findings, finding{
			name, string(item.Severity), item.Message, item.File.Rel, line, item.Rule,
		})
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	if out.Status == "errors" {
		return 1
	}
	return 0
}
