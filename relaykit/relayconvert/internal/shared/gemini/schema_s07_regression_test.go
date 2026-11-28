package gemini

import "testing"

func TestRemoveAdditionalProperties_DeepSchemaAndCaseInsensitiveObject(t *testing.T) {
	// Build a 10-level nested schema (previously truncated at depth 5) with uppercase "OBJECT"
	leaf := map[string]any{
		"type":                 "OBJECT",
		"additionalProperties": false,
		"properties": map[string]any{
			"name": map[string]any{"type": "STRING"},
		},
	}
	cur := leaf
	for i := 0; i < 10; i++ {
		cur = map[string]any{
			"type":                 "OBJECT",
			"additionalProperties": false,
			"properties": map[string]any{
				"child": cur,
			},
		}
	}

	cleaned := RemoveAdditionalProperties(cur, 0)
	node := cleaned.(map[string]any)
	for depth := 0; depth <= 10; depth++ {
		if _, has := node["additionalProperties"]; has {
			t.Fatalf("additionalProperties survived at depth %d", depth)
		}
		if depth < 10 {
			props := node["properties"].(map[string]any)
			node = props["child"].(map[string]any)
		}
	}
}
