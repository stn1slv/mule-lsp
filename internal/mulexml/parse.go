// Package mulexml reads Mule configuration files into a small element tree
// that keeps the position of every tag and attribute value.
package mulexml

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// declaredVersion finds XML 1.1 in a declaration. encoding/xml refuses it, and
// expat reads the file; the replacement has the same length, so offsets stay.
var declaredVersion = regexp.MustCompile(`^(<\?xml\s+version\s*=\s*["'])1\.1`)

var doctype = regexp.MustCompile(`^DOCTYPE\s`)

// ErrNotAnalysed marks a file that can be valid but is not read here, such as
// one with a DOCTYPE.
var ErrNotAnalysed = errors.New("file not analysed")

// SyntaxError says why a text is not well-formed XML, and where.
type SyntaxError struct {
	Message string
	Offset  int
	Position
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("line %d: %s", e.Line+1, e.Message)
}

// Attr is one attribute. Name is the byte offset of its name, with the prefix, Start and End are
// the offsets of its value, without the quotes.
type Attr struct {
	Space, Local, Value string
	Name, Start, End    int
}

// Element is one element. Start is the offset of its "<", TagEnd is the offset
// after the ">" of its start tag, and End is the offset after its end tag.
type Element struct {
	Space, Local       string
	Attrs              []Attr
	Start, TagEnd, End int
	Children           []*Element
}

// Tag returns the start and the end of the name in the start tag, with its prefix.
func (d *Document) Tag(e *Element) (start, end int) {
	start = e.Start + 1
	return start, start + strings.IndexAny(d.Text[start:], space+"/>")
}

// Attr returns the attribute with this name and no namespace.
func (e *Element) Attr(name string) (Attr, bool) {
	for _, attr := range e.Attrs {
		if attr.Space == "" && attr.Local == name {
			return attr, true
		}
	}
	return Attr{}, false
}

// Walk calls visit for the element and everything below it, in document order.
func (e *Element) Walk(visit func(*Element)) {
	visit(e)
	for _, child := range e.Children {
		child.Walk(visit)
	}
}

// InValue reports whether an offset is in the value of an attribute.
func (d *Document) InValue(offset int) bool {
	found := false
	d.Root.Walk(func(element *Element) {
		for _, attr := range element.Attrs {
			found = found || (attr.Start <= offset && offset <= attr.End)
		}
	})
	return found
}

// Document is a parsed configuration file.
type Document struct {
	Text  string
	Root  *Element
	lines []int // the offset where each line starts
}

func (d *Document) line(offset int) int {
	return sort.SearchInts(d.lines, offset+1) - 1
}

func newDocument(text string) *Document {
	d := &Document{Text: text, lines: []int{0}}
	for index := range len(text) {
		if text[index] == '\n' {
			d.lines = append(d.lines, index+1)
		}
	}
	return d
}

type openElement struct {
	element  *Element
	rawName  string
	prefixes map[string]string // the prefixes this element declares
}

type parser struct {
	doc  *Document
	open []openElement
}

// Parse reads a configuration file. The error is a *SyntaxError for a text
// that is not well-formed, and wraps ErrNotAnalysed for a DOCTYPE.
//
// encoding/xml accepts some texts that Mule's parser refuses, such as an
// undeclared prefix, a repeated attribute or a second root element. These
// checks are done here.
func Parse(text string) (*Document, error) {
	p := &parser{doc: newDocument(text)}
	decoder := xml.NewDecoder(strings.NewReader(declaredVersion.ReplaceAllString(text, "${1}1.0")))
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil } // text is decoded
	for {
		start := int(decoder.InputOffset())
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, p.tokenError(err, start)
		}
		if err := p.token(token, start, int(decoder.InputOffset())); err != nil {
			return nil, err
		}
	}
	if len(p.open) > 0 || p.doc.Root == nil {
		return nil, p.fail(len(text), "no element found")
	}
	return p.doc, nil
}

func (p *parser) fail(offset int, message string) error {
	return &SyntaxError{Message: message, Offset: offset, Position: p.doc.Position(offset)}
}

func (p *parser) tokenError(err error, start int) error {
	syntax, ok := errors.AsType[*xml.SyntaxError](err)
	if !ok {
		return p.fail(start, err.Error())
	}
	if syntax.Msg == "unexpected EOF" {
		return p.fail(start, "unclosed token")
	}
	offset := start
	if line := syntax.Line - 1; line > p.doc.line(start) && line < len(p.doc.lines) {
		offset = p.doc.lines[line]
	}
	return p.fail(offset, syntax.Msg)
}

func (p *parser) token(token xml.Token, start, end int) error {
	switch token := token.(type) {
	case xml.StartElement:
		return p.startElement(token, start, end)
	case xml.EndElement:
		return p.endElement(token, start, end)
	case xml.CharData:
		if len(p.open) > 0 {
			return nil
		}
		raw := p.doc.Text[start:end] // a CDATA section is not allowed here, also when it is blank
		if rest := strings.TrimLeft(raw, space); rest != "" {
			return p.fail(end-len(rest), "text outside the root element")
		}
	case xml.ProcInst:
		if strings.EqualFold(token.Target, xmlName) && (token.Target != xmlName || start != 0) {
			return p.fail(start, "XML declaration not at start of file")
		}
	case xml.Directive:
		if p.doc.Root != nil || !doctype.Match(token) {
			return p.fail(start, "not well-formed declaration")
		}
		return fmt.Errorf("%w: a DOCTYPE declaration", ErrNotAnalysed)
	}
	return nil
}

// bindable reports whether a prefix can be declared for a namespace.
func bindable(prefix, uri string) bool {
	return uri != "" && prefix != xmlns && uri != xmlnsURI && (prefix == xmlName) == (uri == xmlURI)
}

// malformed reports a name such as ":a" or "a:", which encoding/xml accepts.
func malformed(name xml.Name) bool {
	return strings.HasPrefix(name.Local, ":") || strings.HasSuffix(name.Local, ":")
}

func rawName(name xml.Name) string {
	if name.Space == "" {
		return name.Local
	}
	return name.Space + ":" + name.Local
}

func (p *parser) startElement(token xml.StartElement, start, end int) error {
	if len(p.open) == 0 && p.doc.Root != nil {
		return p.fail(start, "junk after document element")
	}
	spans, bad := attributeSpans(p.doc.Text[start:end])
	if bad >= 0 || len(spans) != len(token.Attr) {
		return p.fail(start+max(bad, 0), "not well-formed start tag")
	}
	prefixes := map[string]string{}
	for _, attr := range token.Attr {
		switch {
		case attr.Name.Space == xmlns && !bindable(attr.Name.Local, attr.Value):
			return p.fail(start, "the prefix "+attr.Name.Local+" cannot have this namespace")
		case attr.Name.Space == xmlns:
			prefixes[attr.Name.Local] = attr.Value
		case attr.Name.Space == "" && attr.Name.Local == xmlns:
			prefixes[""] = attr.Value
		}
	}
	element := &Element{Local: token.Name.Local, Start: start, TagEnd: end}
	p.open = append(p.open, openElement{element: element, rawName: rawName(token.Name), prefixes: prefixes})
	if malformed(token.Name) {
		return p.fail(start, "not a valid name: "+token.Name.Local)
	}
	space, ok := p.namespace(token.Name.Space)
	if !ok {
		return p.fail(start, "unbound prefix: "+token.Name.Space)
	}
	element.Space = space
	seen := map[xml.Name]bool{}
	for index, attr := range token.Attr {
		if malformed(attr.Name) {
			return p.fail(start+spans[index].name, "not a valid name: "+attr.Name.Local)
		}
		declaration := attr.Name.Space == xmlns || rawName(attr.Name) == xmlns
		name := attr.Name
		if !declaration && name.Space != "" { // the default namespace does not apply to attributes
			if name.Space, ok = p.namespace(name.Space); !ok {
				return p.fail(start, "unbound prefix: "+attr.Name.Space)
			}
		}
		if seen[name] {
			return p.fail(start+spans[index].start, "duplicate attribute: "+rawName(attr.Name))
		}
		seen[name] = true
		if declaration {
			continue
		}
		element.Attrs = append(element.Attrs, Attr{
			Space: name.Space, Local: name.Local, Value: attr.Value,
			Name: start + spans[index].name, Start: start + spans[index].start, End: start + spans[index].end,
		})
	}
	if len(p.open) == 1 {
		p.doc.Root = element
	} else {
		parent := p.open[len(p.open)-2].element
		parent.Children = append(parent.Children, element)
	}
	return nil
}

func (p *parser) endElement(token xml.EndElement, start, end int) error {
	if len(p.open) == 0 || p.open[len(p.open)-1].rawName != rawName(token.Name) {
		return p.fail(start, "mismatched tag: </"+rawName(token.Name)+">")
	}
	p.open[len(p.open)-1].element.End = end
	p.open = p.open[:len(p.open)-1]
	return nil
}

func (p *parser) namespace(prefix string) (string, bool) {
	if prefix == xmlName {
		return xmlURI, true
	}
	for index := len(p.open) - 1; index >= 0; index-- {
		if uri, ok := p.open[index].prefixes[prefix]; ok {
			return uri, true
		}
	}
	return "", prefix == ""
}

const (
	space   = " \t\r\n"
	xmlns   = "xmlns"
	xmlName = "xml"

	xmlURI   = "http://www.w3.org/XML/1998/namespace"
	xmlnsURI = "http://www.w3.org/2000/xmlns/"
)

// span is where an attribute stands in its tag: its name, and the start and the
// end of its value.
type span struct{ name, start, end int }

// attributeSpans returns the span of every attribute in a start tag. bad is the
// offset of the first character that does not fit, or -1.
func attributeSpans(tag string) (spans []span, bad int) {
	at := 1 + strings.IndexAny(tag[1:], space+"/>")
	for {
		next := at + len(tag[at:]) - len(strings.TrimLeft(tag[at:], space))
		if tag[next] == '/' || tag[next] == '>' {
			return spans, -1
		}
		if next == at {
			return nil, at // no space before the attribute
		}
		equals := strings.IndexByte(tag[next:], '=')
		if equals < 0 {
			return nil, next
		}
		quote := next + equals + 1
		quote += len(tag[quote:]) - len(strings.TrimLeft(tag[quote:], space))
		if tag[quote] != '"' && tag[quote] != '\'' {
			return nil, quote
		}
		length := strings.IndexByte(tag[quote+1:], tag[quote])
		if length < 0 {
			return nil, quote
		}
		spans = append(spans, span{next, quote + 1, quote + 1 + length})
		at = quote + length + 2
	}
}
