package botconn

import (
	"encoding/json"
	"strings"
	"testing"
)

// Claude refuses a whole request for one of these shapes, so a bot with such
// a connector could not think at all (DECISIONS 350).
func TestASchemaIsMadeOneAModelTakes(t *testing.T) {
	for _, c := range []struct{ name, in, want, note string }{
		{"nothing to change", `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			`{"properties":{"id":{"type":"string"}},"required":["id"],"type":"object"}`, ""},
		{"no inputs", `{"type":"object"}`, `{"type":"object"}`, ""},
		{"which draft it is", `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","properties":{}}`, `{"properties":{},"type":"object"}`, ""},
		{"one of two inputs", `{"type":"object","properties":{"id":{"type":"string"},"url":{"type":"string"}},"anyOf":[{"required":["id"]},{"required":["url"]}]}`,
			`{"properties":{"id":{"type":"string"},"url":{"type":"string"}},"type":"object"}`,
			`Its input must also match this JSON Schema: {"anyOf":[{"required":["id"]},{"required":["url"]}]}`},
		{"inputs only inside the choice", `{"type":"object","oneOf":[{"$ref":"#/$defs/Make"},{"$ref":"#/$defs/Close"}],"$defs":{
			"Make":{"type":"object","properties":{"do":{"const":"make"},"title":{"type":"string"}},"required":["do","title"]},
			"Close":{"type":"object","properties":{"do":{"const":"close"},"id":{"type":"integer"}},"required":["do","id"]}}}`,
			`{"$defs":{"Close":{"properties":{"do":{"const":"close"},"id":{"type":"integer"}},"required":["do","id"],"type":"object"},"Make":{"properties":{"do":{"const":"make"},"title":{"type":"string"}},"required":["do","title"],"type":"object"}},` +
				`"properties":{"do":{"anyOf":[{"const":"make"},{"const":"close"}]},"id":{"type":"integer"},"title":{"type":"string"}},"type":"object"}`,
			`Its input must also match this JSON Schema: {"oneOf":[{"$ref":"#/$defs/Make"},{"$ref":"#/$defs/Close"}]}`},
		{"every part at once", `{"type":"object","required":["a"],"properties":{"a":{"type":"string"}},"allOf":[{"properties":{"b":{"type":"string"}},"required":["b"]}]}`,
			`{"properties":{"a":{"type":"string"},"b":{"type":"string"}},"required":["a","b"],"type":"object"}`,
			`Its input must also match this JSON Schema: {"allOf":[{"properties":{"b":{"type":"string"}},"required":["b"]}]}`},
		{"an input with a name no model takes", `{"type":"object","properties":{"$.xgafv":{"type":"string"},"q":{"type":"string"}},"required":["q"]}`,
			`{"properties":{"q":{"type":"string"}},"required":["q"],"type":"object"}`, ""},
		{"a choice too long to repeat", `{"type":"object","anyOf":[{"title":"` + strings.Repeat("x", maxRule) + `"}]}`, `{"type":"object"}`, unsaid},
	} {
		t.Run(c.name, func(t *testing.T) {
			var in map[string]any
			if err := json.Unmarshal([]byte(c.in), &in); err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(in)
			fit, note, ok := fitSchema(in)
			got, _ := marshal(fit)
			if !ok || string(got) != c.want || note != c.note {
				t.Errorf("got  %s\nnote %q (%v)\nwant %s\nnote %q", got, note, ok, c.want, c.note)
			}
			if after, _ := json.Marshal(in); string(after) != string(before) {
				t.Errorf("the server's own schema was changed: %s", after)
			}
		})
	}
	var in map[string]any
	_ = json.Unmarshal([]byte(`{"type":"object","properties":{"odd name":{"type":"string"}},"required":["odd name"]}`), &in)
	if _, _, ok := fitSchema(in); ok {
		t.Error("a tool that needs an input no model can name was kept")
	}
}
