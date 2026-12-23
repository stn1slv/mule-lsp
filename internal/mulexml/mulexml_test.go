package mulexml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The texts that are not well-formed are in testdata/cases/xml.

func TestAttributeSpans(t *testing.T) {
	t.Parallel()
	text := "<a xmlns:p='urn:p'>\n  <b one=\"1 > 0\"\n     p:two = 'é𝄞&amp;'\n three=\"x\"/>\n</a>"
	doc, err := Parse(text)
	require.NoError(t, err)
	b := doc.Root.Children[0]
	require.Len(t, b.Attrs, 3)
	assert.Equal(t, "1 > 0", text[b.Attrs[0].Start:b.Attrs[0].End])
	assert.Equal(t, "é𝄞&amp;", text[b.Attrs[1].Start:b.Attrs[1].End])
	assert.Equal(t, "é𝄞&", b.Attrs[1].Value)
	assert.Equal(t, "urn:p", b.Attrs[1].Space)
	assert.Equal(t, "x", text[b.Attrs[2].Start:b.Attrs[2].End])
	assert.Equal(t, "/>", text[b.TagEnd-2:b.TagEnd])
	assert.Equal(t, Position{Line: 1, Character: 2}, doc.Position(b.Start))
	_, ok := b.Attr("two") // the attribute has a namespace
	assert.False(t, ok)
}

func TestPositionsCountUTF16Units(t *testing.T) {
	t.Parallel()
	doc, err := Parse("<a b=\"é𝄞x\"/>\r\n")
	require.NoError(t, err)
	end := doc.Root.Attrs[0].End
	assert.Equal(t, Position{Line: 0, Character: 10}, doc.Position(end)) // é is one unit, 𝄞 is two
	assert.Equal(t, end, doc.Offset(Position{Line: 0, Character: 10}))
	assert.Equal(t, 0, doc.Offset(Position{Line: -1}))
	assert.Equal(t, len(doc.Text), doc.Offset(Position{Line: 9}))
	assert.Equal(t, len(doc.Text)-1, doc.Offset(Position{Line: 0, Character: 99}))
}

func TestDecode(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"utf-8":      "<a>é</a>",
		"utf-8 mark": "\xef\xbb\xbf<a>é</a>",
		"utf-16 le":  "\xff\xfe<\x00a\x00>\x00\xe9\x00<\x00/\x00a\x00>\x00",
		"utf-16 be":  "\xfe\xff\x00<\x00a\x00>\x00\xe9\x00<\x00/\x00a\x00>",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text, err := Decode([]byte(data))
			require.NoError(t, err)
			assert.Equal(t, "<a>é</a>", text)
		})
	}
	text, err := Decode([]byte("<?xml version='1.0' encoding='ISO-8859-1'?><a>\xe9</a>"))
	require.NoError(t, err)
	assert.Contains(t, text, "<a>é</a>")
	_, err = Decode([]byte("<?xml version='1.0' encoding='windows-1252'?><a/>"))
	require.ErrorIs(t, err, ErrNotAnalysed)
}
