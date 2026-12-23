// Package parity compares the rules with mule_lint.py of mule-agent-skills,
// the reference for them.
package parity

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/mule-lsp/internal/project"
	"github.com/stn1slv/mule-lsp/internal/rules"
)

var update = flag.Bool("update", false, "write the expected.json files")

const cases = "../../testdata/cases"

// place is what both implementations must agree on. The message is free.
type place struct {
	Rule string `json:"rule"`
	File string `json:"file"`
	Line int    `json:"line"`
}

func applications(t *testing.T, folder string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(folder, "*", "src", "main", "mule"))
	require.NoError(t, err)
	require.NotEmpty(t, found)
	for index := range found {
		found[index] = filepath.Join(found[index], "..", "..", "..")
	}
	return found
}

func here(t *testing.T, app string) []place {
	t.Helper()
	root, err := filepath.Abs(app)
	require.NoError(t, err)
	loaded, err := project.Load(root, nil)
	require.NoError(t, err)
	findings, _ := rules.Check(loaded)
	places := make([]place, 0, len(findings))
	for _, finding := range findings {
		places = append(places, place{finding.Rule, finding.File.Rel, finding.Line})
	}
	return places
}

func TestCases(t *testing.T) {
	t.Parallel()
	for _, app := range applications(t, cases) {
		t.Run(filepath.Base(app), func(t *testing.T) {
			t.Parallel()
			got := here(t, app)
			golden := filepath.Join(app, "expected.json")
			if *update {
				data, err := json.MarshalIndent(got, "", "  ")
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(golden, append(data, '\n'), 0o600))
			}
			data, err := os.ReadFile(golden) //nolint:gosec // a file of this repository
			require.NoError(t, err)
			var want []place
			require.NoError(t, json.Unmarshal(data, &want))
			assert.Equal(t, want, got)
		})
	}
}

// TestPython runs mule_lint.py on the cases here and on the probes of
// mule-agent-skills. Set MULE_AGENT_SKILLS to a checkout of that repository.
func TestPython(t *testing.T) {
	t.Parallel()
	skills := os.Getenv("MULE_AGENT_SKILLS")
	if skills == "" {
		t.Skip("MULE_AGENT_SKILLS is not set")
	}
	script := filepath.Join(skills, "shared", "scripts", "mule_lint.py")
	for _, app := range append(applications(t, cases), applications(t, filepath.Join(skills, "probes"))...) {
		t.Run(filepath.Base(app), func(t *testing.T) {
			t.Parallel()
			assert.ElementsMatch(t, python(t, script, app), here(t, app))
		})
	}
}

func python(t *testing.T, script, app string) []place {
	t.Helper()
	output, err := exec.CommandContext(t.Context(), "python3", script, "--project", app).Output() //nolint:gosec // a test tool
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		require.Equal(t, 1, exit.ExitCode(), "%s", exit.Stderr) // 1: the application has errors
	} else {
		require.NoError(t, err)
	}
	var result struct {
		Findings []place `json:"findings"`
	}
	require.NoError(t, json.Unmarshal(output, &result))
	return slices.DeleteFunc(result.Findings, func(p place) bool { return !slices.Contains(rules.Names, p.Rule) })
}
