package mcp

import (
	"encoding/json"
	"testing"
)

// listedTools marshals the tools/list payload exactly as dispatch builds it and
// reads it back as raw JSON. The assertions below have to run on the wire bytes:
// a nil map and an empty one are indistinguishable in Go and differ only after
// marshalling, which is where the bug this file guards against lived.
func listedTools(t *testing.T) []struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
} {
	t.Helper()

	raw, err := json.Marshal(map[string]any{"tools": tools()})
	if err != nil {
		t.Fatalf("marshal tools/list: %v", err)
	}

	var listed struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listed.Tools) == 0 {
		t.Fatal("tools/list advertised no tools")
	}
	return listed.Tools
}

// A client validates the tools/list result as a whole, so one malformed
// inputSchema costs every tool in the response and not just the offending one.
// object(nil) used to leave properties as a nil map, which marshals as null;
// the two argument-less tools took the other seven down with them.
func TestToolsListSchemasAreWellFormed(t *testing.T) {
	fields := []struct {
		key  string
		want string
		open byte
	}{
		{"type", "a string", '"'},
		{"properties", "an object", '{'},
		{"required", "an array", '['},
	}

	for _, tool := range listedTools(t) {
		if tool.Name == "" {
			t.Error("tool advertised with an empty name")
		}
		if tool.Description == "" {
			t.Errorf("%s: advertised with an empty description", tool.Name)
		}

		var schema map[string]json.RawMessage
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Errorf("%s: inputSchema is not a JSON object: %v", tool.Name, err)
			continue
		}

		for _, field := range fields {
			value, ok := schema[field.key]
			if !ok {
				t.Errorf("%s: inputSchema is missing %q", tool.Name, field.key)
				continue
			}
			if len(value) == 0 || value[0] != field.open {
				t.Errorf("%s: inputSchema.%s must marshal as %s, got %s",
					tool.Name, field.key, field.want, value)
			}
		}
	}
}

// Every name in required must be a declared property, or a client that builds
// its call from the schema cannot satisfy it.
func TestToolsListRequiredNamesAreDeclared(t *testing.T) {
	for _, tool := range listedTools(t) {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Errorf("%s: inputSchema is not a JSON object: %v", tool.Name, err)
			continue
		}
		for _, name := range schema.Required {
			if _, ok := schema.Properties[name]; !ok {
				t.Errorf("%s: required names %q, which is not a declared property", tool.Name, name)
			}
		}
	}
}

// Aliases resolve on tools/call but are deliberately kept out of tools/list, so
// a client sees each tool once under its canonical name.
func TestToolsListAdvertisesCanonicalNamesOnly(t *testing.T) {
	advertised := map[string]bool{}
	for _, tool := range listedTools(t) {
		if advertised[tool.Name] {
			t.Errorf("%s: advertised more than once", tool.Name)
		}
		advertised[tool.Name] = true
	}

	for _, tool := range tools() {
		for _, alias := range tool.Aliases {
			if advertised[alias] {
				t.Errorf("%s: alias for %s is advertised in tools/list", alias, tool.Name)
			}
		}
	}
}
