package botconn

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// A model takes a tool's input schema only in some shapes. Claude refuses a
// whole request, and so the bot's whole turn, when one tool in it has a choice
// ("anyOf", "oneOf", "allOf") at the top of its input, or an input whose name
// has other characters than these (DECISIONS 350). Real servers list such tools.
var inputName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

const (
	maxRule = 1500 // characters of what a schema can no longer say, told in words
	unsaid  = "This tool has more rules for its input than are listed here. If it refuses a call, read why and correct it."
)

// fitSchema turns a tool's input schema into one a model takes. It only ever
// asks for less: the server still checks every call by its own rules, and note
// tells the model the ones that were taken out. ok is false when the tool
// cannot be called at all: it needs an input that has no name a model can use.
func fitSchema(fields map[string]any) (fit map[string]any, note string, ok bool) {
	fit = make(map[string]any, len(fields))
	for k, v := range fields {
		fit[k] = v
	}
	delete(fit, "$schema")
	props := map[string]any{}
	if p, ok := fit["properties"].(map[string]any); ok {
		for k, v := range p {
			props[k] = v
		}
	}
	needs := names(fit["required"])

	rules := map[string]any{}
	for _, word := range []string{"allOf", "anyOf", "oneOf"} {
		list, has := fit[word]
		if !has {
			continue
		}
		delete(fit, word)
		rules[word] = list
		parts, _ := list.([]any)
		found := map[string][]any{}
		for _, part := range parts {
			branch := follow(fields, part)
			p, _ := branch["properties"].(map[string]any)
			for k, v := range p {
				if _, own := props[k]; !own && !slices.ContainsFunc(found[k], func(x any) bool { return same(x, v) }) {
					found[k] = append(found[k], v)
				}
			}
			if word == "allOf" {
				needs = append(needs, names(branch["required"])...)
			}
		}
		for k, ways := range found {
			props[k] = ways[0]
			if len(ways) > 1 {
				props[k] = map[string]any{"anyOf": ways} // below the top it is allowed
			}
		}
	}

	slices.Sort(needs)
	needs = slices.Compact(needs)
	for k := range props {
		if inputName.MatchString(k) {
			continue
		}
		if slices.Contains(needs, k) {
			return nil, "", false
		}
		delete(props, k)
	}
	if len(props) > 0 || fit["properties"] != nil {
		fit["properties"] = props
	}
	if len(needs) > 0 {
		fit["required"] = needs
	}
	if len(rules) > 0 {
		note = unsaid
		if b, err := marshal(rules); err == nil && len(b) <= maxRule {
			note = "Its input must also match this JSON Schema: " + string(b)
		}
	}
	return fit, note, true
}

// follow is a part of a schema, or what it points to in the same schema.
func follow(root map[string]any, part any) map[string]any {
	m, _ := part.(map[string]any)
	ref, _ := m["$ref"].(string)
	for _, defs := range []string{"$defs", "definitions"} {
		if name, ok := strings.CutPrefix(ref, "#/"+defs+"/"); ok {
			list, _ := root[defs].(map[string]any)
			m, _ = list[name].(map[string]any)
			break
		}
	}
	return m
}

func names(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func same(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}
