package mcp

import (
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
)

// schemaFor is T's inferred input schema with per-field tightening: the
// enums and bounds a field's description alone can only ask for. The SDK
// validates every call against it before a handler runs, and the agent
// reads the allowed values straight off the schema instead of guessing
// from prose.
func schemaFor[T any](edits map[string]func(*jsonschema.Schema)) *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(fmt.Sprintf("schemaFor: %v", err))
	}
	for name, edit := range edits {
		p, ok := s.Properties[name]
		if !ok {
			// A renamed field must not silently lose its constraint.
			panic(fmt.Sprintf("schemaFor: no property %q", name))
		}
		edit(p)
	}
	return s
}

func oneOf(vals ...string) func(*jsonschema.Schema) {
	return func(s *jsonschema.Schema) {
		s.Enum = make([]any, len(vals))
		for i, v := range vals {
			s.Enum[i] = v
		}
	}
}

func positive(s *jsonschema.Schema) {
	zero := 0.0
	s.ExclusiveMinimum = &zero
}
