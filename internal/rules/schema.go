package rules

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
	"github.com/stn1slv/mule-lsp/internal/project"
)

// The namespaces of the tables below.
const (
	core       = "http://www.mulesoft.org/schema/mule/core"
	ee         = "http://www.mulesoft.org/schema/mule/ee/core"
	http       = "http://www.mulesoft.org/schema/mule/http"
	kafka      = "http://www.mulesoft.org/schema/mule/kafka"
	sockets    = "http://www.mulesoft.org/schema/mule/sockets"
	munit      = "http://www.mulesoft.org/schema/mule/munit"
	munitTools = "http://www.mulesoft.org/schema/mule/munit-tools"
)

// prefixes says how messages write a namespace.
var prefixes = map[string]string{
	ee: "ee:", http: "http:", kafka: "kafka:", sockets: "sockets:", munit: "munit:", munitTools: "munit-tools:",
}

const (
	errorHandler = "error-handler"
	subFlow      = "sub-flow"

	responseTimeoutUnit = "responseTimeoutUnit"

	timeoutUnit  = "Remove it: responseTimeout is in milliseconds"
	timeoutPlace = "Set responseTimeout, in milliseconds, on http:request-config or http:request"
)

type tag struct{ space, local string }

func (t tag) String() string { return prefixes[t.space] + t.local }

// unknownAttributes holds attributes that an element does not have, and what to
// write.
var unknownAttributes = map[tag]map[string]string{
	{http, "request"}:        {responseTimeoutUnit: timeoutUnit, "responseTimeUnit": timeoutUnit},
	{http, "request-config"}: {responseTimeoutUnit: timeoutUnit, "responseTimeUnit": timeoutUnit},
	{http, "request-connection"}: {
		"responseTimeout":   timeoutPlace,
		responseTimeoutUnit: timeoutPlace,
		"connectionTimeout": "Set connectionTimeout, in milliseconds, on sockets:tcp-client-socket-properties, " +
			"inside http:client-socket-properties",
	},
	{sockets, "tcp-client-socket-properties"}: {
		"connectionTimeoutUnit": "Remove it: connectionTimeout is in milliseconds",
	},
	{core, "set-payload"}: {"mediaType": "Write mimeType"},
	{kafka, "message-listener"}: {
		"topic": "Name the topic in kafka:topic-patterns of the kafka:consumer-config",
		"outputMimeType": "Remove it: the payload is the record as bytes, so read it in DataWeave, such as " +
			"read(payload, 'application/json')",
	},
	{munit, "enable-flow-source"}: {"name": "Write value"},
	{munitTools, "error"}: {
		"description": "It takes typeId, and then the description is empty, or cause, such as " +
			"#[java!java::lang::RuntimeException::new('text')], and then the type is MULE:UNKNOWN",
	},
}

// unknownElements holds elements that do not exist, and the element to write.
var unknownElements = map[tag]string{
	{core, "cron-scheduling-strategy"}:   "cron, inside the scheduling-strategy of the scheduler",
	{core, "error-handling"}:             errorHandler,
	{kafka, "consumer-connection"}:       "kafka:consumer-plaintext-connection",
	{kafka, "consumer-plain-connection"}: "kafka:consumer-plaintext-connection",
	{kafka, "producer-plain-connection"}: "kafka:producer-plaintext-connection",
	{munitTools, "before"}:               "munit-tools:before-call",
	{munitTools, "then-throw"}:           `munit-tools:then-return with <munit-tools:error typeId="..."/> in it`,
}

// childOrder holds the children of the same namespace that must come in this
// order. Other children are not judged.
var childOrder = map[tag][]string{
	{http, "request"}: {"body", "headers", "uri-params", "query-params", "response-validator"},
	{ee, "transform"}: {"message", "variables"},
}

var nullExpression = regexp.MustCompile(`^#\[(?:\s*output\s[^\]]*---)?\s*null\s*\]$`)

// schema reports common mistakes that the schemas of Mule, of a connector or of
// MUnit refuse. It is not a check against the whole schema.
func schema(file *project.File) []Finding {
	var findings []Finding
	// mark is the text to underline; the line is always the line of the element.
	add := func(element *mulexml.Element, start, end int, message string) {
		doc := file.Doc
		findings = append(findings, Finding{
			ruleSchema, Error, message, file, doc.Position(element.Start).Line + 1, doc.Position(start), doc.Position(end),
		})
	}
	file.Doc.Root.Walk(func(element *mulexml.Element) {
		name := tag{element.Space, element.Local}
		for _, attr := range element.Attrs {
			if fix, ok := unknownAttributes[name][attr.Local]; ok && attr.Space == "" {
				message := refused(fmt.Sprintf("%s has no attribute %s", name, attr.Local), fix)
				add(element, attr.Name, attr.Name+len(attr.Local), message)
			}
		}
		if cause, ok := causeOfType(element); ok {
			add(element, cause.Name, cause.Name+len(cause.Local), name.String()+" has both typeId and cause, "+
				"so the test ends with an error. Keep typeId to mock an error type.")
		}
		if instead, ok := unknownElements[name]; ok {
			start, end := file.Doc.Tag(element)
			add(element, start, end, refused(fmt.Sprintf("There is no element %s", name), "Write "+instead))
		}
		for _, child := range slices.Concat(outOfOrder(element), aroundHandler(element)) {
			start, end := file.Doc.Tag(child.element)
			add(child.element, start, end, child.message)
		}
	})
	return findings
}

func refused(problem, fix string) string {
	return problem + ", so Mule refuses the file. " + fix + "."
}

// causeOfType returns the cause of a munit-tools:error that also has a typeId.
// MUnit then takes only null as the cause: an exception and a text both end the
// test.
func causeOfType(element *mulexml.Element) (mulexml.Attr, bool) {
	if element.Space != munitTools || element.Local != "error" {
		return mulexml.Attr{}, false
	}
	_, typed := element.Attr("typeId")
	cause, ok := element.Attr("cause")
	return cause, typed && ok && !nullExpression.MatchString(strings.TrimSpace(cause.Value))
}

type misplaced struct {
	element *mulexml.Element
	message string
}

// outOfOrder returns the children that stand after a child that must follow
// them. One wrong place gives one finding, not one for each child after it.
func outOfOrder(parent *mulexml.Element) []misplaced {
	holder := tag{parent.Space, parent.Local}
	order := childOrder[holder]
	var found []misplaced
	var before []string
	for _, child := range parent.Children {
		place := slices.Index(order, child.Local)
		if child.Space != parent.Space || place < 0 {
			continue
		}
		later := slices.IndexFunc(before, func(name string) bool { return slices.Index(order, name) > place })
		if later >= 0 {
			prefix := prefixes[parent.Space]
			problem := fmt.Sprintf("%s stands after %s", tag{child.Space, child.Local}, prefix+before[later])
			fix := fmt.Sprintf("The order in %s is %s", holder, prefix+strings.Join(order, ", "+prefix))
			found = append(found, misplaced{child, refused(problem, fix)})
			before = nil
		}
		before = append(before, child.Local)
	}
	return found
}

// aroundHandler returns an error-handler in a sub-flow, and the first child
// after each error-handler, which must be the last element.
func aroundHandler(parent *mulexml.Element) []misplaced {
	if parent.Space != core || !slices.Contains([]string{"flow", "try", subFlow}, parent.Local) {
		return nil
	}
	var found []misplaced
	closed := false // an error-handler stands before this child
	for _, child := range parent.Children {
		handler := child.Space == core && child.Local == errorHandler
		switch {
		case handler && parent.Local == subFlow:
			found = append(found, misplaced{child, refused("A sub-flow cannot hold an error-handler",
				"Put it in a try inside the sub-flow, or in the flow that calls it")})
		case closed:
			problem := fmt.Sprintf("%s stands after the error-handler of its %s", tag{child.Space, child.Local}, parent.Local)
			fix := "The error-handler must be the last element of the " + parent.Local
			found = append(found, misplaced{child, refused(problem, fix)})
			closed = false
		}
		closed = closed || handler
	}
	return found
}
