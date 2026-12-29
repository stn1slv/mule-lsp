package project

import (
	"slices"
	"strings"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
)

const (
	core       = "http://www.mulesoft.org/schema/mule/core"
	apiGateway = "http://www.mulesoft.org/schema/mule/api-gateway"
	apikit     = "http://www.mulesoft.org/schema/mule/mule-apikit"
	munit      = "http://www.mulesoft.org/schema/mule/munit"
	munitTools = "http://www.mulesoft.org/schema/mule/munit-tools"
	wsc        = "http://www.mulesoft.org/schema/mule/wsc"

	flowRef = "flow-ref"
)

// ConfigRef is the attribute that the rule config-ref checks.
const ConfigRef = "config-ref"

type place struct{ space, element, attr string }

// ofElement says which attribute of an element names a flow or a global element.
var ofElement = map[place]Kind{
	{core, flowRef, "name"}:                                  Flow,
	{apiGateway, "autodiscovery", "flowRef"}:                 Flow,
	{apikit, "flow-mapping", flowRef}:                        Flow,
	{munit, "enable-flow-source", "value"}:                   Flow,
	{munitTools, "then-call", "flow"}:                        Flow,
	{core, "error-handler", "ref"}:                           Global,
	{core, "on-error", "ref"}:                                Global,
	{core, "configuration", "defaultErrorHandler-ref"}:       Global,
	{wsc, "http-transport-configuration", "requesterConfig"}: Global,
}

// ofAnyElement holds the attributes that name a global element wherever they stand.
var ofAnyElement = []string{ConfigRef, "tlsContext", "objectStore", "cachingStrategy-ref"}

// Kind says which names a symbol can match.
type Kind int

// The kinds of names.
const (
	Flow   Kind = iota // a flow or a sub-flow
	Global             // another named top-level element, such as an http:request-config
)

// Symbol is one place that defines or uses a name.
type Symbol struct {
	Kind       Kind
	Name       string
	Definition bool
	File       *File
	Element    *mulexml.Element
	Attr       mulexml.Attr     // the attribute that holds the name
	Top        *mulexml.Element // the top-level element that holds the symbol, such as a flow
}

// Call reports whether a symbol is a flow-ref. Other references to a flow, such
// as the flowRef of an autodiscovery, do not call it.
func (s Symbol) Call() bool {
	return !s.Definition && s.Element.Space == core && s.Element.Local == flowRef
}

// Dynamic reports whether a name is only known at run time.
func Dynamic(name string) bool {
	return strings.Contains(name, "${") || strings.Contains(name, "#[")
}

func symbols(file *File) []Symbol {
	var found []Symbol
	var top *mulexml.Element
	references := func(element *mulexml.Element) {
		for _, attr := range element.Attrs {
			if attr.Space != "" {
				continue
			}
			kind, ok := ofElement[place{element.Space, element.Local, attr.Local}]
			if !ok && slices.Contains(ofAnyElement, attr.Local) {
				kind, ok = Global, true
			}
			if ok {
				found = append(found, Symbol{kind, attr.Value, false, file, element, attr, top})
			}
		}
	}
	for _, top = range file.Doc.Root.Children {
		element := top
		if name, ok := element.Attr("name"); ok {
			kind := Global
			if element.Space == core && (element.Local == "flow" || element.Local == "sub-flow") {
				kind = Flow
			}
			found = append(found, Symbol{kind, name.Value, true, file, element, name, element})
		}
		element.Walk(references)
	}
	return found
}

// At returns the symbol at an offset of a file. An agent often gives a position
// that is on the right line but not on the name, so the symbol of the start tag
// there, and then a symbol that starts on that line, also counts. In the value
// of another attribute, such as path="...", only an empty answer is right:
// it can name something that is not a symbol here.
func (p *Project) At(file *File, offset int) (Symbol, bool) {
	line := file.Doc.Position(offset).Line
	matches := []func(Symbol) bool{
		func(s Symbol) bool { return s.Attr.Start <= offset && offset <= s.Attr.End },
		func(s Symbol) bool { return s.Element.Start <= offset && offset < s.Element.TagEnd },
		func(s Symbol) bool { return file.Doc.Position(s.Attr.Start).Line == line },
	}
	if file.Doc.InValue(offset) {
		matches = matches[:1]
	}
	for _, match := range matches {
		for _, symbol := range p.Symbols {
			if symbol.File == file && match(symbol) {
				return symbol, true
			}
		}
	}
	return Symbol{}, false
}

// Definitions returns the places that define the name of a symbol. A file of
// the application does not see what an MUnit suite defines.
func (p *Project) Definitions(of Symbol) []Symbol {
	return slices.DeleteFunc(p.same(of, true), func(s Symbol) bool { return s.File.Test && !of.File.Test })
}

// References returns the places that use the name of a symbol.
func (p *Project) References(of Symbol) []Symbol {
	return p.same(of, false)
}

func (p *Project) same(of Symbol, definition bool) []Symbol {
	var found []Symbol
	if Dynamic(of.Name) { // two equal expressions can mean different names
		return nil
	}
	for _, symbol := range p.Symbols {
		if symbol.Kind == of.Kind && symbol.Name == of.Name && symbol.Definition == definition {
			found = append(found, symbol)
		}
	}
	return found
}
