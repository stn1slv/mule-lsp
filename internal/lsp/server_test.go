package lsp

import (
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
)

const (
	audit  = "global.xml:3" // where the sub-flow audit is defined
	head   = `<mule xmlns="http://www.mulesoft.org/schema/mule/core" xmlns:http="http://www.mulesoft.org/schema/mule/http">`
	global = head + "\n<http:request-config name=\"orders-http\"/>\n<sub-flow name=\"audit\"/>\n</mule>\n"
	orders = head + "\n<flow name=\"orders\">\n<http:request config-ref=\"orders-http\"/>\n<flow-ref name=\"audit\"/>\n</flow>\n</mule>\n"
	suite  = head + "\n<flow-ref name=\"audit\"/>\n</mule>\n"
)

type fixture struct {
	*servertest.Harness
	t      *testing.T
	folder string
}

func start(t *testing.T) fixture {
	t.Helper()
	f := fixture{t: t, folder: filepath.Join(t.TempDir(), "apps", "orders app")}
	f.write("src/main/mule/global.xml", global)
	f.write("src/main/mule/orders.xml", orders)
	f.write("src/test/munit/suite.xml", suite)
	f.write("pom.xml", "<project/>")
	h := newHandler("test")
	f.Harness = servertest.New(t, h, servertest.WithServerOptions(h.options(slog.New(slog.DiscardHandler))...))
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
