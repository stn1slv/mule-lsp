// Package rules holds the checks. Every rule is a port of the rule with the
// same name in mule_lint.py of mule-agent-skills, which is the reference: both
// must report the same file and line. The words of a message can differ.
package rules

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
	"github.com/stn1slv/mule-lsp/internal/project"
)

const (
	ruleXML       = "xml"
	ruleConfigRef = "config-ref"
	ruleSchema    = "schema"
)

// Names lists the rules that are ported, in the order they run.
var Names = []string{ruleXML, ruleConfigRef, ruleSchema}

// Severity is the weight of a finding.
type Severity string

// The severities, with the names that mule_lint.py prints.
const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Finding is one problem. Start and End are the text to mark in File. Line,
// counted from 1, is the line that mule_lint.py reports: where the element
// starts, also when the attribute stands on a later line. It is 0 when the
// finding is about the whole file.
type Finding struct {
	Rule       string
	Severity   Severity
	Message    string
	File       *project.File
	Line       int
	Start, End mulexml.Position
}

// Check runs every rule. complete is false when a file of the application could
// not be read, so some rules did not run. An MUnit suite does not count: it is
// checked only with the rules xml and schema.
//
// Known difference: mule_lint.py reads a suite with a DOCTYPE, and this parser
// does not, so here such a suite gets a warning of the rule xml.
func Check(p *project.Project) (findings []Finding, complete bool) {
	complete = true
	for _, file := range p.Files {
		if file.Err != nil {
			findings = append(findings, unreadable(file))
			complete = complete && file.Test
		}
	}
	if complete { // a file that could not be read can define the missing names
		findings = append(findings, configRefs(p)...)
	}
	for _, file := range p.Files {
		if file.Doc != nil {
			findings = append(findings, schema(file)...)
		}
	}
	return findings, complete
}

func unreadable(file *project.File) Finding {
	if syntax, ok := errors.AsType[*mulexml.SyntaxError](file.Err); ok {
		return Finding{ruleXML, Error, "Not well-formed XML: " + syntax.Message, file, syntax.Line + 1, syntax.Position, syntax.Position}
	}
	return Finding{Rule: ruleXML, Severity: Warning, Message: "The file was not checked: " + file.Err.Error(), File: file}
}

func configRefs(p *project.Project) []Finding {
	names := map[string]bool{}
	for _, symbol := range p.Symbols {
		if symbol.Definition && !symbol.File.Test {
			names[symbol.Name] = true
		}
	}
	var missing []project.Symbol
	for _, symbol := range p.Symbols {
		reference := !symbol.Definition && !symbol.File.Test && symbol.Attr.Local == project.ConfigRef
		if reference && !project.Dynamic(symbol.Name) && !names[symbol.Name] {
			missing = append(missing, symbol)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if len(p.Unreadable) > 0 { // the names can come from these imports: one finding for all
		var targets []string
		for _, symbol := range missing {
			targets = append(targets, symbol.Name)
		}
		slices.Sort(targets)
		message := fmt.Sprintf(
			"config-ref names no global element in the project files: %s. The element can come from an import that "+
				"was not read, such as one from a dependency jar: %s.",
			strings.Join(slices.Compact(targets), ", "), strings.Join(p.Unreadable, ", "),
		)
		return []Finding{at(missing[0], message)}
	}
	var findings []Finding
	for _, symbol := range missing {
		message := fmt.Sprintf("config-ref '%s' does not name a global element in the project files%s.",
			symbol.Name, known(p, symbol.Element.Space))
		findings = append(findings, at(symbol, message))
	}
	return findings
}

func at(symbol project.Symbol, message string) Finding {
	doc := symbol.File.Doc
	return Finding{
		ruleConfigRef, Warning, message, symbol.File, doc.Position(symbol.Element.Start).Line + 1,
		doc.Position(symbol.Attr.Start), doc.Position(symbol.Attr.End),
	}
}

// known lists the global elements that the reference could mean.
func known(p *project.Project, space string) string {
	var names []string
	for _, symbol := range p.Symbols {
		if symbol.Definition && !symbol.File.Test && symbol.Element.Space == space {
			names = append(names, symbol.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	const limit = 20
	suffix := ""
	if len(names) > limit {
		names, suffix = names[:limit], ", ..."
	}
	return "; global elements in the same namespace: " + strings.Join(names, ", ") + suffix
}
