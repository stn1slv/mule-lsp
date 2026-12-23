package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRun(t *testing.T) {
	t.Parallel()
	check := func(folder string) []string { return []string{"check", "-project", folder} }
	for name, test := range map[string]struct {
		args []string
		code int
		json bool
	}{
		"clean":          {check("../../testdata/cases/clean"), 0, true},
		"warnings only":  {check("../../testdata/cases/config-ref"), 0, true},
		"errors":         {check("../../testdata/cases/xml"), 1, true},
		"no application": {check("."), 2, false},
		"unknown flag":   {[]string{"check", "-x"}, 2, false},
		"no command":     {nil, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			assert.Equal(t, test.code, run(test.args, &stdout, &stderr))
			if !test.json {
				assert.Empty(t, stdout.String())
				assert.NotEmpty(t, stderr.String())
				return
			}
			var got result
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
			assert.Equal(t, test.code == 1, got.Status == "errors")
		})
	}
}
