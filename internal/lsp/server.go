// Package lsp connects the project index and the rules to an editor or an
// agent through the Language Server Protocol.
package lsp

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/url"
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
	_ server.LifecycleHandler             = (*handler)(nil)
	_ server.ClientHandler                = (*handler)(nil)
	_ server.TextDocumentSyncHandler      = (*handler)(nil)
	_ server.TextDocumentSaveHandler      = (*handler)(nil)
	_ server.DefinitionHandler            = (*handler)(nil)
	_ server.DidChangeWatchedFilesHandler = (*handler)(nil)
	_ server.ReferencesHandler            = (*handler)(nil)
)

type handler struct {
	version string
	client  *server.Client
	store   *document.Store
	watch   sync.Once // asks the client for changes on disk

	mu        sync.Mutex
	folders   []string                         // the workspace folders
	canWatch  bool                             // the client accepts a registration for changes on disk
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

func (h *handler) Initialize(_ context.Context, params *protocol.InitializeParams) (*protocol.InitializeResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, folder := range params.WorkspaceFolders {
		if path, ok := toPath(folder.URI); ok {
			h.folders = append(h.folders, path)
		}
	}
	if root := params.RootURI; len(h.folders) == 0 && root != nil { //nolint:staticcheck // for a client without workspace folders
		if path, ok := toPath(*root); ok {
			h.folders = append(h.folders, path)
		}
	}
	if workspace := params.Capabilities.Workspace; workspace != nil && workspace.DidChangeWatchedFiles != nil {
		dynamic := workspace.DidChangeWatchedFiles.DynamicRegistration
		h.canWatch = dynamic != nil && *dynamic
	}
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
	canWatch := h.canWatch
	h.mu.Unlock()
	if canWatch {
		h.watch.Do(func() { go h.registerWatcher(ctx) }) // the answer can come after the next notification
	}
	return h.check(ctx, path)
}

// registerWatcher asks the client to report changes on disk. Before the first
// document is open there are no diagnostics that such a change can make wrong.
func (h *handler) registerWatcher(ctx context.Context) {
	options, _ := json.Marshal(protocol.DidChangeWatchedFilesRegistrationOptions{ // a struct of strings always encodes
		Watchers: []protocol.FileSystemWatcher{{GlobPattern: "**/src/**/*.xml"}},
	})
	// Without the registration, the next change or save of a document checks again.
	_ = h.client.RegisterCapability(ctx, &protocol.RegistrationParams{Registrations: []protocol.Registration{{
		ID: "mule-files", Method: "workspace/didChangeWatchedFiles",
		RegisterOptions: options,
	}}})
}

// DidChangeWatchedFiles checks each application with a changed file once, when
// the client already shows findings of it. A change can come from outside the
// editor, such as a git checkout.
func (h *handler) DidChangeWatchedFiles(ctx context.Context, params *protocol.DidChangeWatchedFilesParams) error {
	changed := map[string]bool{}
	for _, change := range params.Changes {
		if path, ok := toPath(change.URI); ok {
			if root, ok := project.FindRoot(path); ok {
				changed[root] = true
			}
		}
	}
	h.mu.Lock()
	known := slices.Sorted(maps.Keys(h.published))
	h.mu.Unlock()
	for _, path := range known {
		if root, ok := project.FindRoot(path); ok && changed[root] {
			delete(changed, root)
			if err := h.check(ctx, path); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *handler) DidChange(ctx context.Context, params *protocol.DidChangeTextDocumentParams) error {
	return h.checkURI(ctx, params.TextDocument.URI)
}

// DidSave checks again: other files of the application can be new on disk.
func (h *handler) DidSave(ctx context.Context, params *protocol.DidSaveTextDocumentParams) error {
	return h.checkURI(ctx, params.TextDocument.URI)
}

// DidClose checks again, now with the file on disk: a change that was not saved
// is gone. All other diagnostics stay: Copilot CLI closes a document after every
// request.
func (h *handler) DidClose(ctx context.Context, params *protocol.DidCloseTextDocumentParams) error {
	path, ok := toPath(params.TextDocument.URI)
	if !ok {
		return nil
	}
	h.mu.Lock()
	delete(h.open, path)
	h.mu.Unlock()
	return h.check(ctx, path)
}

func (h *handler) checkURI(ctx context.Context, uri protocol.DocumentURI) error {
	path, ok := toPath(uri)
	if !ok {
		return nil
	}
	return h.check(ctx, path)
}

// check publishes the findings of the application that holds path, for each
// file whose findings changed. The first time, path gets its list also when it
// is empty, because a client can wait for it.
func (h *handler) check(ctx context.Context, path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := map[string][]protocol.Diagnostic{path: {}}
	if app, ok := h.load(path); ok {
		for old := range h.published { // also a file that is gone now
			if strings.HasPrefix(old, app.Root+string(filepath.Separator)) {
				found[old] = []protocol.Diagnostic{}
			}
		}
		findings, _ := rules.Check(app)
		for _, finding := range findings {
			found[finding.File.Path] = append(found[finding.File.Path], diagnostic(finding))
		}
	}
	paths := make([]string, 0, len(found))
	for other := range found {
		if last, known := h.published[other]; !known || !same(found[other], last) {
			paths = append(paths, other)
		}
	}
	slices.Sort(paths)
	for _, changed := range paths {
		err := h.client.PublishDiagnostics(ctx, &protocol.PublishDiagnosticsParams{
			URI: h.uri(changed), Diagnostics: found[changed],
		})
		if err != nil {
			return err
		}
		h.published[changed] = found[changed]
	}
	return nil
}

// load reads the application that holds path. The caller holds mu.
func (h *handler) load(path string) (*project.Project, bool) {
	root, ok := project.FindRoot(path)
	if !ok {
		return nil, false
	}
	return h.loadRoot(root)
}

func (h *handler) loadRoot(root string) (*project.Project, bool) {
	app, err := project.Load(root, func(name string) (string, error) {
		if uri, ok := h.open[name]; ok {
			if text, ok := h.store.Text(uri); ok {
				return strings.TrimPrefix(text, "\uFEFF"), nil // already decoded
			}
		}
		return project.ReadDisk(name)
	}, slices.Sorted(maps.Keys(h.open))...)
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
		return x.Range == y.Range && x.Message == y.Message && string(x.Code) == string(y.Code) && *x.Severity == *y.Severity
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
