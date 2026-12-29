package lsp

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	protocol "github.com/owenrumney/go-lsp/lsp"
	"github.com/owenrumney/go-lsp/servertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
)

const (
	audit     = "global.xml:3" // where the sub-flow audit is defined
	suiteFile = "src/test/munit/suite.xml"
	head      = `<mule xmlns="http://www.mulesoft.org/schema/mule/core" xmlns:http="http://www.mulesoft.org/schema/mule/http">`
	global    = head + "\n<http:request-config name=\"orders-http\"/>\n<sub-flow name=\"audit\"/>\n</mule>\n"
	orders    = head + "\n<flow name=\"orders\">\n<http:request config-ref=\"orders-http\"/>\n<flow-ref name=\"audit\"/>\n</flow>\n</mule>\n"
	suite     = head + "\n<test name=\"audited\"><flow-ref name=\"audit\"/></test>\n</mule>\n"
)

type fixture struct {
	*servertest.Harness
	t      *testing.T
	folder string
}

func start(t *testing.T) fixture {
	t.Helper()
	return startWith(t, func(workspace protocol.DocumentURI) *protocol.InitializeParams {
		return &protocol.InitializeParams{WorkspaceFolders: []protocol.WorkspaceFolder{{URI: workspace, Name: "all"}}}
	})
}

func startWith(t *testing.T, params func(workspace protocol.DocumentURI) *protocol.InitializeParams) fixture {
	t.Helper()
	f := fixture{t: t, folder: filepath.Join(t.TempDir(), "apps", "orders app")}
	f.write("src/main/mule/global.xml", global)
	f.write("src/main/mule/orders.xml", orders)
	f.write(suiteFile, suite)
	f.write("pom.xml", "<project/>")
	h := newHandler("test")
	f.Harness = servertest.New(t, h, servertest.WithServerOptions(h.options(slog.New(slog.DiscardHandler))...),
		servertest.WithInitializeParams(params(f.uri("../.."))))
	return f
}

func (f fixture) write(name, text string) {
	f.t.Helper()
	path := filepath.Join(f.folder, filepath.FromSlash(name))
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(f.t, os.WriteFile(path, []byte(text), 0o600))
}

func (f fixture) uri(name string) protocol.DocumentURI {
	return newHandler("").uri(filepath.Join(f.folder, filepath.FromSlash(name)))
}

// published waits until a file has this number of diagnostics.
func (f fixture) published(name string, count int) []protocol.Diagnostic {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		for _, params := range f.AllDiagnostics() {
			if params.URI == f.uri(name) {
				return len(f.Diagnostics(f.uri(name))) == count
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond, "%s: %d diagnostics", name, count)
	return f.Diagnostics(f.uri(name))
}

func (f fixture) places(found []protocol.Location, err error) []string {
	f.t.Helper()
	require.NoError(f.t, err)
	places := make([]string, 0, len(found))
	for _, location := range found {
		path, ok := toPath(location.URI)
		require.True(f.t, ok)
		places = append(places, fmt.Sprintf("%s:%d", filepath.Base(path), location.Range.Start.Line+1))
	}
	return places
}

func TestAnUnsavedChangeBreaksAReferenceInAnotherFile(t *testing.T) {
	t.Parallel()
	f := start(t)
	name := f.uri("src/main/mule/global.xml")
	require.NoError(t, f.DidOpen(name, "xml", global))
	f.published("src/main/mule/global.xml", 0)
	require.NoError(t, f.DidChange(name, 2, head+"\n<sub-flow name=\"audit\"/>\n</mule>\n"))
	assert.Equal(t, protocol.Position{Line: 2, Character: 26}, f.published("src/main/mule/orders.xml", 1)[0].Range.Start)
	require.NoError(t, f.DidChange(name, 3, global))
	f.published("src/main/mule/orders.xml", 0)
}

func TestASuiteGetsSchemaDiagnosticsOnTheNameThatIsWrong(t *testing.T) {
	t.Parallel()
	f := start(t)
	name := suiteFile
	text := head + "\n<test name=\"a\"><set-payload value=\"x\"\n  mediaType = \"a/b\"/><http:request><http:headers/><http:body/></http:request></test>\n</mule>\n"
	require.NoError(t, f.DidOpen(f.uri(name), "xml", text))
	found := f.published(name, 2)
	assert.Equal(t, span(mulexml.Position{Line: 2, Character: 2}, mulexml.Position{Line: 2, Character: 11}), found[0].Range)
	assert.Equal(t, span(mulexml.Position{Line: 2, Character: 51}, mulexml.Position{Line: 2, Character: 60}), found[1].Range)
	assert.JSONEq(t, `"schema"`, string(found[0].Code))
	require.NoError(t, f.DidChange(f.uri(name), 2, suite))
	f.published(name, 0)
}

func TestAnOpenDocumentIsTextWhateverItsEncodingSays(t *testing.T) {
	t.Parallel()
	f := start(t)
	name := suiteFile
	text := `<?xml version="1.0" encoding="ISO-8859-1"?>` + "\n" + head + `<set-payload value="éé" mediaType="a"/></mule>`
	require.NoError(t, f.DidOpen(f.uri(name), "xml", text))
	assert.Equal(t, len(head)+24, f.published(name, 1)[0].Range.Start.Character)
}

func TestClosingAnUnsavedChangeClearsItsDiagnostics(t *testing.T) {
	t.Parallel()
	f := start(t)
	for _, name := range []string{suiteFile, "src/main/mule/new.xml"} {
		require.NoError(t, f.DidOpen(f.uri(name), "xml", head+"<error-handling/></mule>"))
		f.published(name, 1)
		require.NoError(t, f.DidClose(f.uri(name)))
		f.published(name, 0)
	}
}

func TestAFileThatIsNotPartOfAnApplicationHasNoDiagnostics(t *testing.T) {
	t.Parallel()
	f := start(t)
	require.NoError(t, f.DidOpen(f.uri("pom.xml"), "xml", "<broken"))
	f.published("pom.xml", 0)
	require.NoError(t, f.DidOpen("file:///no/such/folder/a.xml", "xml", "<broken"))
	require.NoError(t, f.DidOpen("untitled:a", "xml", "<broken"))
}

func TestNavigation(t *testing.T) {
	t.Parallel()
	f := start(t)
	name := f.uri("src/main/mule/orders.xml")
	for _, character := range []int{0, 16, 20} { // the line, the name, the end of the tag
		assert.Equal(t, []string{audit}, f.places(f.Definition(name, 3, character)))
	}
	assert.Equal(t, []string{"global.xml:2"}, f.places(f.Definition(name, 2, 30)))
	assert.Empty(t, f.places(f.Definition(name, 4, 0)))
	assert.Equal(t, []string{"orders.xml:4", "suite.xml:2"}, f.places(f.References(name, 3, 16, false)))
	assert.Equal(t, []string{audit, "orders.xml:4", "suite.xml:2"}, f.places(f.References(name, 3, 16, true)))
	assert.Empty(t, f.places(f.Definition(f.uri("pom.xml"), 0, 1)))
}

func TestTheValueOfAnotherAttributeIsNotTheSymbolOfItsTag(t *testing.T) {
	t.Parallel()
	f := start(t)
	tags := []string{
		`<http:listener-config name="l"><http:listener-connection host="here"/></http:listener-config>`,
		`<flow name="a"><http:request path="here" config-ref="orders-http"/></flow>`,
	}
	text := head + "\n" + strings.Join(tags, "\n") + "\n</mule>\n"
	f.write("src/main/mule/a.xml", text)
	name := f.uri("src/main/mule/a.xml")
	for index, tag := range tags {
		at := strings.Index(tag, "here")
		assert.Empty(t, f.places(f.Definition(name, index+1, at+1)))
		assert.Empty(t, f.places(f.References(name, index+1, at+1, true)))
	}
	assert.Equal(t, []string{"global.xml:2"}, f.places(f.Definition(name, 2, strings.Index(tags[1], "path"))))
}

func TestReferencesThatAreNotAFlowRefOrAConfigRef(t *testing.T) {
	t.Parallel()
	f := start(t)
	lines := []string{
		`<mule xmlns="http://www.mulesoft.org/schema/mule/core" xmlns:http="http://www.mulesoft.org/schema/mule/http"`,
		` xmlns:tls="http://www.mulesoft.org/schema/mule/tls" xmlns:os="http://www.mulesoft.org/schema/mule/os"`,
		` xmlns:ee="http://www.mulesoft.org/schema/mule/ee/core" xmlns:apikit="http://www.mulesoft.org/schema/mule/mule-apikit"`,
		` xmlns:api-gateway="http://www.mulesoft.org/schema/mule/api-gateway">`,
		`<tls:context name="the-tls"/>`,
		`<os:object-store name="the-store"/>`,
		`<ee:object-store-caching-strategy name="the-cache"`,
		` objectStore="the-store"/>`,
		`<error-handler name="the-handler"/>`,
		`<flow name="api"/>`,
		`<configuration defaultErrorHandler-ref="the-handler"/>`,
		`<api-gateway:autodiscovery apiId="1" flowRef="api"/>`,
		`<apikit:config name="router"><apikit:flow-mappings>`,
		`<apikit:flow-mapping resource="/a" action="get" flow-ref="api"/></apikit:flow-mappings></apikit:config>`,
		`<http:request-config name="h"><http:request-connection tlsContext="the-tls"/></http:request-config>`,
		`<flow name="b">`,
		`<ee:cache cachingStrategy-ref="the-cache"/><os:store key="k" objectStore="none"/>`,
		`<idempotent-message-validator objectStore="the-store"/>`,
		`<try><error-handler>`,
		`<on-error ref="the-handler"/></error-handler></try>`,
		`<error-handler ref="the-handler"/>`,
		`</flow>`,
		`</mule>`,
	}
	f.write("src/main/mule/a.xml", strings.Join(lines, "\n"))
	f.write("src/test/munit/a.xml", `<mule xmlns:munit="http://www.mulesoft.org/schema/mule/munit"><munit:test name="t">
<munit:enable-flow-sources><munit:enable-flow-source value="api"/></munit:enable-flow-sources></munit:test></mule>`)
	name := f.uri("src/main/mule/a.xml")
	for _, test := range []struct {
		name       string
		definition int
		references []int
	}{
		{"the-tls", 5, []int{15}},
		{"the-store", 6, []int{8, 18}},
		{"the-cache", 7, []int{17}},
		{"the-handler", 9, []int{11, 20, 21}},
		{"api", 10, []int{12, 14}},
	} {
		want := []string{}
		for _, line := range test.references {
			want = append(want, fmt.Sprintf("a.xml:%d", line))
			at := strings.Index(lines[line-1], `"`+test.name+`"`) + 1
			assert.Equal(t, []string{fmt.Sprintf("a.xml:%d", test.definition)}, f.places(f.Definition(name, line-1, at)))
		}
		if test.name == "api" {
			want = append(want, "a.xml:2") // the suite
		}
		at := strings.Index(lines[test.definition-1], `"`+test.name+`"`) + 1
		assert.Equal(t, want, f.places(f.References(name, test.definition-1, at, false)), test.name)
	}

	items, err := f.PrepareCallHierarchy(name, 11, strings.Index(lines[11], `"api"`)+1)
	require.NoError(t, err)
	require.Len(t, items, 1)
	incoming, err := f.IncomingCalls(items[0])
	require.NoError(t, err)
	assert.Empty(t, incoming) // none of them calls the flow
	require.NoError(t, f.DidOpen(name, "xml", strings.Join(lines, "\n")))
	f.published("src/main/mule/a.xml", 0) // the rule config-ref does not check them
}

func TestReferencesInMockedCallsAndSoapConfigurations(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.write("src/main/mule/soap.xml", `<mule xmlns:wsc="http://www.mulesoft.org/schema/mule/wsc"><wsc:config name="soap"><wsc:connection>
<wsc:custom-transport-configuration><wsc:http-transport-configuration requesterConfig="orders-http"/>
</wsc:custom-transport-configuration></wsc:connection></wsc:config></mule>`)
	f.write("src/test/munit/mock.xml", `<mule xmlns="http://www.mulesoft.org/schema/mule/core" xmlns:munit-tools="http://www.mulesoft.org/schema/mule/munit-tools">
<flow name="answer"/>
<flow name="t"><munit-tools:mock-when><munit-tools:then-call flow="answer"/></munit-tools:mock-when></flow></mule>`)
	name := f.uri("src/main/mule/global.xml")
	assert.Equal(t, []string{"orders.xml:3", "soap.xml:2"}, f.places(f.References(name, 1, 28, false)))
	name = f.uri("src/test/munit/mock.xml")
	assert.Equal(t, []string{"mock.xml:3"}, f.places(f.References(name, 1, 13, false)))
	assert.Equal(t, []string{"mock.xml:2"}, f.places(f.Definition(name, 2, 68)))
}

func TestAChangeOnDiskChecksAgain(t *testing.T) {
	t.Parallel()
	dynamic := true
	f := startWith(t, func(workspace protocol.DocumentURI) *protocol.InitializeParams {
		return &protocol.InitializeParams{
			WorkspaceFolders: []protocol.WorkspaceFolder{{URI: workspace, Name: "all"}},
			Capabilities: protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
				DidChangeWatchedFiles: &protocol.DynamicRegistrationCapability{DynamicRegistration: &dynamic},
			}},
		}
	})
	change := func(name, text string) {
		f.write(name, text)
		require.NoError(t, f.DidChangeWatchedFiles(&protocol.DidChangeWatchedFilesParams{
			Changes: []protocol.FileEvent{{URI: f.uri(name), Type: protocol.FileChanged}},
		}))
	}
	change("src/main/mule/global.xml", head+"\n<sub-flow name=\"audit\"/>\n</mule>\n")
	require.NoError(t, f.DidOpen(f.uri("src/main/mule/orders.xml"), "xml", orders))
	f.published("src/main/mule/orders.xml", 1)
	assert.Len(t, f.AllDiagnostics(), 1) // nothing for the change before the first open document
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := f.WaitForClientRequest(ctx, "client/registerCapability")
	require.NoError(t, err)
	assert.Contains(t, string(request.Params), "**/src/**/*.xml")

	change("src/main/mule/global.xml", global)
	f.published("src/main/mule/orders.xml", 0)
}

func TestAClientWithoutWorkspaceFolders(t *testing.T) {
	t.Parallel()
	f := startWith(t, func(workspace protocol.DocumentURI) *protocol.InitializeParams {
		return &protocol.InitializeParams{RootURI: &workspace} //nolint:staticcheck // what an older client sends
	})
	found, err := f.WorkspaceSymbol("orders-http")
	require.NoError(t, err)
	assert.Len(t, found, 1)
}

func TestAFileThatIsNotOnDiskYet(t *testing.T) {
	t.Parallel()
	f := start(t)
	name := f.uri("src/main/mule/new.xml")
	require.NoError(t, f.DidOpen(name, "xml", strings.ReplaceAll(orders, "orders-http", "wrong")))
	f.published("src/main/mule/new.xml", 1)
	assert.Equal(t, []string{audit}, f.places(f.Definition(name, 3, 16)))
}

func TestADeletedFileLosesItsDiagnostics(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.write("src/main/mule/broken.xml", "<mule>")
	name := f.uri("src/main/mule/global.xml")
	require.NoError(t, f.DidOpen(name, "xml", global))
	f.published("src/main/mule/broken.xml", 1)
	require.NoError(t, os.Remove(filepath.Join(f.folder, "src", "main", "mule", "broken.xml")))
	require.NoError(t, f.DidSave(name))
	f.published("src/main/mule/broken.xml", 0)
}

func TestTheSameDiagnosticsAreSentOnce(t *testing.T) {
	t.Parallel()
	f := start(t)
	name := f.uri("src/main/mule/orders.xml")
	wrong := strings.ReplaceAll(orders, "orders-http", "wrong")
	require.NoError(t, f.DidOpen(name, "xml", wrong))
	f.published("src/main/mule/orders.xml", 1)
	require.NoError(t, f.DidSave(name))
	require.NoError(t, f.DidChange(name, 2, orders))
	f.published("src/main/mule/orders.xml", 0)
	assert.Len(t, f.AllDiagnostics(), 2)
}

func TestNamesThatMustNotMatch(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.write("src/main/mule/a.xml", head+"\n<http:request config-ref=\"only-in-test\"/>\n<http:request config-ref=\"${c}\"/>\n</mule>")
	f.write("src/test/munit/a.xml", head+"\n<http:request-config name=\"only-in-test\"/>\n<http:request config-ref=\"${c}\"/>\n</mule>")
	name := f.uri("src/main/mule/a.xml")
	assert.Empty(t, f.places(f.Definition(name, 1, 30)))
	assert.Empty(t, f.places(f.References(name, 2, 30, true)))
}

func TestSymbols(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.write("target/classes/src/main/mule/global.xml", global)
	symbols, err := f.DocumentSymbol(f.uri("src/main/mule/global.xml"))
	require.NoError(t, err)
	require.Len(t, symbols, 2)
	assert.Equal(t, "orders-http", symbols[0].Name)
	assert.Equal(t, "request-config", symbols[0].Detail)
	assert.Equal(t, protocol.SymbolKindFunction, symbols[1].Kind)
	assert.Equal(t, protocol.Position{Line: 2, Character: 24}, symbols[1].Range.End)

	found, err := f.WorkspaceSymbol("ORDERS")
	require.NoError(t, err)
	require.Len(t, found, 2)
	assert.Equal(t, "orders", found[0].Name) // the shortest name first
	assert.Equal(t, "orders app", found[0].ContainerName)
}

func TestCallHierarchy(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.write("src/main/mule/more.xml", head+`
<flow name="twice"><flow-ref name="audit"/><flow-ref name="audit"/><flow-ref name="orders"/><flow-ref name="${x}"/></flow>
</mule>`)
	items, err := f.PrepareCallHierarchy(f.uri("src/main/mule/orders.xml"), 3, 16)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "audit", items[0].Name)

	incoming, err := f.IncomingCalls(items[0])
	require.NoError(t, err)
	require.Len(t, incoming, 3)
	assert.Equal(t, "twice", incoming[0].From.Name)
	assert.Len(t, incoming[0].FromRanges, 2)
	assert.Equal(t, "orders", incoming[1].From.Name)
	assert.Equal(t, "audited", incoming[2].From.Name) // a test counts as a caller

	outgoing, err := f.OutgoingCalls(incoming[0].From)
	require.NoError(t, err)
	require.Len(t, outgoing, 2)
	assert.Equal(t, "audit", outgoing[0].To.Name)
	assert.Len(t, outgoing[0].FromRanges, 2)
	assert.Equal(t, "orders", outgoing[1].To.Name)

	items, err = f.PrepareCallHierarchy(f.uri("src/main/mule/orders.xml"), 2, 30) // a config-ref
	require.NoError(t, err)
	assert.Empty(t, items)
}
