package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// On a file system that keeps case apart, the import names no file.
func TestAnImportWithOtherCaseIsNotASecondFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	folder := filepath.Join(root, "src", "main", "mule")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	text := `<mule xmlns="http://www.mulesoft.org/schema/mule/core"><import file="Common.xml"/></mule>`
	require.NoError(t, os.WriteFile(filepath.Join(folder, "common.xml"), []byte(text), 0o600))
	app, err := Load(root, nil)
	require.NoError(t, err)
	assert.Len(t, app.Files, 1)
}
