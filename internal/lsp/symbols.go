package lsp

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"

	protocol "github.com/owenrumney/go-lsp/lsp"
	"github.com/owenrumney/go-lsp/server"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
	"github.com/stn1slv/mule-lsp/internal/project"
)

var (
	_ server.DocumentSymbolHandler  = (*handler)(nil)
	_ server.WorkspaceSymbolHandler = (*handler)(nil)
	_ server.CallHierarchyHandler   = (*handler)(nil)
)

// DocumentSymbol lists the flows and global elements of a file.
func (h *handler) DocumentSymbol(_ context.Context, params *protocol.DocumentSymbolParams) ([]protocol.DocumentSymbol, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := []protocol.DocumentSymbol{}
	path, ok := toPath(params.TextDocument.URI)
	if !ok {
		return found, nil
	}
	app, ok := h.load(path)
	if !ok {
		return found, nil
	}
	for _, symbol := range app.Symbols {
		if symbol.Definition && symbol.File.Path == path {
			whole, name := ranges(symbol)
			found = append(found, protocol.DocumentSymbol{
				Name: symbol.Name, Detail: symbol.Element.Local, Kind: kind(symbol), Range: whole, SelectionRange: name,
			})
		}
	}
	return found, nil
}

// WorkspaceSymbol finds flows and global elements by a part of their name, in
// every application of the workspace. An exact name comes first.
func (h *handler) WorkspaceSymbol(_ context.Context, params *protocol.WorkspaceSymbolParams) ([]protocol.SymbolInformation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	const limit = 100
	query := strings.ToLower(params.Query)
	found := []protocol.SymbolInformation{}
	for _, folder := range h.folders {
		for _, root := range project.FindApplications(folder) {
			app, ok := h.loadRoot(root)
			if !ok {
				continue
			}
			for _, symbol := range app.Symbols {
				if !symbol.Definition || !strings.Contains(strings.ToLower(symbol.Name), query) {
					continue
				}
				_, name := ranges(symbol)
				found = append(found, protocol.SymbolInformation{
					Name: symbol.Name, Kind: kind(symbol), ContainerName: filepath.Base(root),
					Location: protocol.Location{URI: h.uri(symbol.File.Path), Range: name},
				})
			}
		}
	}
	slices.SortStableFunc(found, func(a, b protocol.SymbolInformation) int {
		return cmp.Compare(len(a.Name), len(b.Name))
	})
	return found[:min(len(found), limit)], nil
}

// PrepareCallHierarchy returns the flow at a position, or the flow that a
// flow-ref there calls.
func (h *handler) PrepareCallHierarchy(_ context.Context, params *protocol.CallHierarchyPrepareParams) ([]protocol.CallHierarchyItem, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	items := []protocol.CallHierarchyItem{}
	app, symbol, ok := h.symbol(params.TextDocumentPositionParams)
	if !ok || symbol.Kind != project.Flow {
		return items, nil
	}
	for _, definition := range app.Definitions(symbol) {
		items = append(items, h.item(definition))
	}
	return items, nil
}

// IncomingCalls lists the flows that call a flow, each once.
func (h *handler) IncomingCalls(_ context.Context, params *protocol.CallHierarchyIncomingCallsParams) ([]protocol.CallHierarchyIncomingCall, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	calls := []protocol.CallHierarchyIncomingCall{}
	app, flow, ok := h.flow(params.Item)
	if !ok {
		return calls, nil
	}
	var last *mulexml.Element
	for _, reference := range app.References(flow) {
		if !reference.Call() {
			continue
		}
		_, at := ranges(reference)
		if reference.Top == last {
			calls[len(calls)-1].FromRanges = append(calls[len(calls)-1].FromRanges, at)
			continue
		}
		if caller, ok := owner(app, reference); ok {
			calls = append(calls, protocol.CallHierarchyIncomingCall{From: h.item(caller), FromRanges: []protocol.Range{at}})
			last = reference.Top
		}
	}
	return calls, nil
}

// OutgoingCalls lists the flows that a flow calls, each once.
func (h *handler) OutgoingCalls(_ context.Context, params *protocol.CallHierarchyOutgoingCallsParams) ([]protocol.CallHierarchyOutgoingCall, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	calls := []protocol.CallHierarchyOutgoingCall{}
	app, flow, ok := h.flow(params.Item)
	if !ok {
		return calls, nil
	}
	index := map[string]int{}
	for _, symbol := range app.Symbols {
		if !symbol.Call() || symbol.Top != flow.Element {
			continue
		}
		_, at := ranges(symbol)
		if known, ok := index[symbol.Name]; ok {
			calls[known].FromRanges = append(calls[known].FromRanges, at)
			continue
		}
		for _, target := range app.Definitions(symbol) {
			index[symbol.Name] = len(calls)
			calls = append(calls, protocol.CallHierarchyOutgoingCall{To: h.item(target), FromRanges: []protocol.Range{at}})
		}
	}
	return calls, nil
}

// flow finds the flow that an item from PrepareCallHierarchy names.
func (h *handler) flow(item protocol.CallHierarchyItem) (*project.Project, project.Symbol, bool) {
	app, symbol, ok := h.symbol(protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: item.URI}, Position: item.SelectionRange.Start,
	})
	return app, symbol, ok && symbol.Definition && symbol.Kind == project.Flow
}

// owner returns the definition of the top-level element that holds a reference.
func owner(app *project.Project, reference project.Symbol) (project.Symbol, bool) {
	for _, symbol := range app.Symbols {
		if symbol.Definition && symbol.Element == reference.Top {
			return symbol, true
		}
	}
	return project.Symbol{}, false
}

func (h *handler) item(symbol project.Symbol) protocol.CallHierarchyItem {
	whole, name := ranges(symbol)
	return protocol.CallHierarchyItem{
		Name: symbol.Name, Kind: kind(symbol), Detail: symbol.File.Rel, URI: h.uri(symbol.File.Path),
		Range: whole, SelectionRange: name,
	}
}

// ranges returns the range of the element of a symbol and that of its name.
func ranges(symbol project.Symbol) (whole, name protocol.Range) {
	doc := symbol.File.Doc
	return span(doc.Position(symbol.Element.Start), doc.Position(symbol.Element.End)),
		span(doc.Position(symbol.Attr.Start), doc.Position(symbol.Attr.End))
}

func kind(symbol project.Symbol) protocol.SymbolKind {
	if symbol.Kind == project.Flow {
		return protocol.SymbolKindFunction
	}
	return protocol.SymbolKindObject
}
