// Package lsp connects the project index and the rules to an editor or an
// agent through the Language Server Protocol.
package lsp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/owenrumney/go-lsp/document"
	protocol "github.com/owenrumney/go-lsp/lsp"
	"github.com/owenrumney/go-lsp/server"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
	"github.com/stn1slv/mule-lsp/internal/project"
	"github.com/stn1slv/mule-lsp/internal/rules"
)

const source = "mule-lsp"

var (
	_ server.LifecycleHandler        = (*handler)(nil)
	_ server.ClientHandler           = (*handler)(nil)
	_ server.TextDocumentSyncHandler = (*handler)(nil)
	_ server.TextDocumentSaveHandler = (*handler)(nil)
	_ server.DefinitionHandler       = (*handler)(nil)
	_ server.ReferencesHandler       = (*handler)(nil)
)

type handler struct {
	version string
	client  *server.Client
	store   *document.Store

	mu        sync.Mutex
	open      map[string]protocol.DocumentURI  // path -> the URI the client uses for it
	published map[string][]protocol.Diagnostic // path -> what the client shows now
}

// Serve answers a client on stdin and stdout until it disconnects. Nothing else
// may write to stdout: a client drops a server that does.
func Serve(ctx context.Context, version string, logger *slog.Logger) error {
	h := newHandler(version)
	return server.NewServer(h, h.options(logger)...).Run(ctx, server.RunStdio())
}

func newHandler(version string) *handler {
	return &handler{
		version:   version,
		store:     document.NewStore(),
		open:      map[string]protocol.DocumentURI{},
		published: map[string][]protocol.Diagnostic{},
	}
}

func (h *handler) options(logger *slog.Logger) []server.Option {
	return []server.Option{server.WithDocumentStore(h.store), server.WithLogger(logger)}
}

func (h *handler) SetClient(client *server.Client) { h.client = client }

func (h *handler) Initialize(context.Context, *protocol.InitializeParams) (*protocol.InitializeResult, error) {
	return &protocol.InitializeResult{ServerInfo: &protocol.ServerInfo{Name: source, Version: h.version}}, nil
}

func (h *handler) Shutdown(context.Context) error { return nil }

func (h *handler) DidOpen(ctx context.Context, params *protocol.DidOpenTextDocumentParams) error {
	path, ok := toPath(params.TextDocument.URI)
	if !ok {
		return nil
	}
	h.mu.Lock()
	h.open[path] = params.TextDocument.URI
	h.mu.Unlock()
	return h.check(ctx, path)
}

func (h *handler) DidChange(ctx context.Context, params *protocol.DidChangeTextDocumentParams) error {
	return h.checkURI(ctx, params.TextDocument.URI)
}

// DidSave checks again: other files of the application can be new on disk.
func (h *handler) DidSave(ctx context.Context, params *protocol.DidSaveTextDocumentParams) error {
	return h.checkURI(ctx, params.TextDocument.URI)
}

// DidClose keeps the diagnostics: they are about the application on disk, and
// Copilot CLI closes a document after every request.
func (h *handler) DidClose(_ context.Context, params *protocol.DidCloseTextDocumentParams) error {
	if path, ok := toPath(params.TextDocument.URI); ok {
		h.mu.Lock()
		delete(h.open, path)
		h.mu.Unlock()
	}
	return nil
}

func (h *handler) checkURI(ctx context.Context, uri protocol.DocumentURI) error {
	path, ok := toPath(uri)
	if !ok {
		return nil
	}
	return h.check(ctx, path)
}

// check publishes the findings of the application that holds path: always for
// path, and for another file when its findings changed. A file outside an
// application, such as another project's XML, gets an empty list.
func (h *handler) check(ctx context.Context, path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := map[string][]protocol.Diagnostic{path: {}}
	if app, ok := h.load(path); ok {
		for _, file := range app.Files {
			found[file.Path] = []protocol.Diagnostic{}
		}
		findings, _ := rules.Check(app)
		for _, finding := range findings {
			found[finding.File.Path] = append(found[finding.File.Path], diagnostic(finding))
		}
	}
	paths := make([]string, 0, len(found))
	for other := range found {
		if other == path || !same(found[other], h.published[other]) {
			paths = append(paths, other)
		}
	}
	slices.Sort(paths)
	for _, changed := range paths {
		h.published[changed] = found[changed]
		err := h.client.PublishDiagnostics(ctx, &protocol.PublishDiagnosticsParams{
			URI: h.uri(changed), Diagnostics: found[changed],
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// load reads the application that holds path. The caller holds mu.
func (h *handler) load(path string) (*project.Project, bool) {
	root, ok := project.FindRoot(path)
	if !ok {
		return nil, false
	}
	app, err := project.Load(root, func(name string) ([]byte, error) {
		if uri, ok := h.open[name]; ok {
			if text, ok := h.store.Text(uri); ok {
				return []byte(text), nil
			}
		}
		return os.ReadFile(name) //nolint:gosec // a file of the application that the client opened
	})
	return app, err == nil
}

func (h *handler) Definition(_ context.Context, params *protocol.DefinitionParams) ([]protocol.Location, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	app, symbol, ok := h.symbol(params.TextDocumentPositionParams)
	if !ok {
		return []protocol.Location{}, nil
	}
	return h.locations(app.Definitions(symbol)), nil
}

func (h *handler) References(_ context.Context, params *protocol.ReferenceParams) ([]protocol.Location, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	app, symbol, ok := h.symbol(params.TextDocumentPositionParams)
	if !ok {
		return []protocol.Location{}, nil
	}
	found := app.References(symbol)
	if params.Context.IncludeDeclaration {
		found = append(app.Definitions(symbol), found...)
	}
	return h.locations(found), nil
}

func (h *handler) symbol(at protocol.TextDocumentPositionParams) (*project.Project, project.Symbol, bool) {
	path, ok := toPath(at.TextDocument.URI)
	if !ok {
		return nil, project.Symbol{}, false
	}
	app, ok := h.load(path)
	if !ok {
		return nil, project.Symbol{}, false
	}
	file := app.File(path)
	if file == nil || file.Doc == nil {
		return nil, project.Symbol{}, false
	}
	offset := file.Doc.Offset(mulexml.Position{Line: at.Position.Line, Character: at.Position.Character})
	symbol, ok := app.At(file, offset)
	return app, symbol, ok
}

func (h *handler) locations(symbols []project.Symbol) []protocol.Location {
	found := make([]protocol.Location, 0, len(symbols))
	for _, symbol := range symbols {
		doc := symbol.File.Doc
		found = append(found, protocol.Location{
			URI:   h.uri(symbol.File.Path),
			Range: span(doc.Position(symbol.Attr.Start), doc.Position(symbol.Attr.End)),
		})
	}
	return found
}

func diagnostic(finding rules.Finding) protocol.Diagnostic {
	severity := protocol.SeverityWarning
	if finding.Severity == rules.Error {
		severity = protocol.SeverityError
	}
	code, _ := json.Marshal(finding.Rule) // a string always encodes
	return protocol.Diagnostic{
		Range: span(finding.Start, finding.End), Severity: &severity, Code: code, Source: source, Message: finding.Message,
	}
}

func same(a, b []protocol.Diagnostic) bool {
	return slices.EqualFunc(a, b, func(x, y protocol.Diagnostic) bool {
		return x.Range == y.Range && x.Message == y.Message && string(x.Code) == string(y.Code)
	})
}

func span(start, end mulexml.Position) protocol.Range {
	return protocol.Range{
		Start: protocol.Position{Line: start.Line, Character: start.Character},
		End:   protocol.Position{Line: end.Line, Character: end.Character},
	}
}

// uri returns the URI of a path as the client writes it. The caller holds mu.
func (h *handler) uri(path string) protocol.DocumentURI {
	if uri, ok := h.open[path]; ok {
		return uri
	}
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") { // C:/app
		slashed = "/" + slashed
	}
	return protocol.DocumentURI((&url.URL{Scheme: "file", Path: slashed}).String())
}

func toPath(uri protocol.DocumentURI) (string, bool) {
	parsed, err := url.Parse(string(uri))
	if err != nil || parsed.Scheme != "file" {
		return "", false
	}
	path := parsed.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
	}
	return filepath.Clean(filepath.FromSlash(path)), true
}
