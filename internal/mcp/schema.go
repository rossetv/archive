package mcp

import (
	"reflect"
	"slices"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
)

// choices are the fields that take one of a fixed set, by name.
var choices = map[string][]any{
	"mode":     {"", "keyword", "meaning"},
	"sort":     {"", "newest", "oldest", "added", "title"},
	"statuses": {"ready", "processing", "needs", "needs_look"},
	"op":       append(slices.Clone(bulkOps), refusedOp),
	"what":     {"text", "classify", "retry"},
}

// valueFields describes the fields of api.SetRef, which carries no tags.
var valueFields = map[string]string{
	"id":   "the id of an existing value",
	"name": "its name, instead of an id",
}

// schemas keeps one schema per input type: the SDK's cache goes by pointer, so
// a new one for every request would pile up there.
var schemas sync.Map

func inputSchema[In any]() *jsonschema.Schema {
	key := reflect.TypeFor[In]()
	if s, ok := schemas.Load(key); ok {
		return s.(*jsonschema.Schema)
	}
	s, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err) // the input types are fixed, so every test run would hit it
	}
	complete(s)
	if key == reflect.TypeFor[createAttributeIn]() {
		// Elsewhere a kind is the list a value is in.
		s.Properties["kind"].Enum = []any{"one", "several", "id", "text", "date", "amount"}
	}
	if key == reflect.TypeFor[searchIn]() {
		// A search can be ordered by match, and not by title.
		s.Properties["sort"].Enum = []any{"", "best", "newest", "oldest", "added"}
	}
	kept, _ := schemas.LoadOrStore(key, s)
	return kept.(*jsonschema.Schema)
}

// complete adds what struct tags cannot: the choices of a field, and the
// descriptions of nested values.
func complete(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	complete(s.Items)
	for name, p := range s.Properties {
		if enum, ok := choices[name]; ok {
			if p.Items != nil {
				p.Items.Enum = enum
			} else {
				p.Enum = enum
			}
		}
		if p.Description == "" {
			p.Description = valueFields[name]
		}
		complete(p)
	}
}
