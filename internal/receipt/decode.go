package receipt

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"unicode/utf8"
)

// Limits from DESIGN 6.1. Characters are runes.
const (
	maxBytes        = 8192
	maxSummaryChars = 280
	maxNeedsChars   = 500
	maxArtifacts    = 20
	maxDutyLen      = 48
	maxKindLen      = 32
)

// Every error names a rule and never quotes the receipt.
var (
	errTooLarge  = fmt.Errorf("larger than %d bytes", maxBytes)
	errNotJSON   = errors.New("not valid JSON")
	errNotObject = errors.New("not a JSON object")
	errV         = errors.New("v must be 1")
	errStatus    = errors.New("status must be ok, partial, failed or blocked")
	errSummary   = fmt.Errorf("summary must be text of 1 to %d characters", maxSummaryChars)
	errDuty      = fmt.Errorf("duty must be null or a slug of 1 to %d characters: a-z, 0-9 and -", maxDutyLen)
	errArtifacts = errors.New("artifacts must be a list")
	errTooMany   = fmt.Errorf("more than %d artifacts", maxArtifacts)
	errKind      = fmt.Errorf("kind must be 1 to %d characters: a-z and _", maxKindLen)
	errURL       = errors.New("url must be an http or https link")
	errTitle     = errors.New("title must be text")
	errNeeds     = fmt.Errorf("needs must be null or text of at most %d characters", maxNeedsChars)
)

func missing(field string) error { return fmt.Errorf("%s is missing", field) }

// inArtifact names the artifact, counting from 1, that broke a rule.
func inArtifact(i int, err error) error { return fmt.Errorf("artifact %d: %w", i+1, err) }

// decode reads one receipt and checks it against DESIGN 6.1. Unknown fields
// are ignored. Keys match exactly.
func decode(payload string) (*Receipt, error) {
	if len(payload) > maxBytes {
		return nil, errTooLarge
	}
	data := []byte(payload)
	if !json.Valid(data) {
		return nil, errNotJSON
	}
	obj, ok := object(data)
	if !ok {
		return nil, errNotObject
	}

	r := &Receipt{}

	v, ok := get[int](obj, "v")
	switch {
	case !ok:
		return nil, errV
	case v == nil:
		return nil, missing("v")
	case *v != 1:
		return nil, errV
	}
	r.V = *v

	status, ok := get[string](obj, "status")
	switch {
	case !ok:
		return nil, errStatus
	case status == nil:
		return nil, missing("status")
	}
	switch s := Status(*status); s {
	case StatusOK, StatusPartial, StatusFailed, StatusBlocked:
		r.Status = s
	default:
		return nil, errStatus
	}

	summary, ok := get[string](obj, "summary")
	switch {
	case !ok:
		return nil, errSummary
	case summary == nil:
		return nil, missing("summary")
	case *summary == "" || utf8.RuneCountInString(*summary) > maxSummaryChars:
		return nil, errSummary
	}
	r.Summary = *summary

	duty, ok := get[string](obj, "duty")
	if !ok || (duty != nil && !isSlug(*duty)) {
		return nil, errDuty
	}
	r.Duty = duty

	arts, err := artifacts(obj)
	if err != nil {
		return nil, err
	}
	r.Artifacts = arts

	needs, ok := get[string](obj, "needs")
	if !ok || (needs != nil && utf8.RuneCountInString(*needs) > maxNeedsChars) {
		return nil, errNeeds
	}
	r.Needs = needs

	return r, nil
}

func artifacts(obj map[string]json.RawMessage) ([]Artifact, error) {
	items, ok := get[[]json.RawMessage](obj, "artifacts")
	switch {
	case !ok:
		return nil, errArtifacts
	case items == nil || len(*items) == 0:
		return nil, nil
	case len(*items) > maxArtifacts:
		return nil, errTooMany
	}

	out := make([]Artifact, 0, len(*items))
	for i, item := range *items {
		a, ok := object(item)
		if !ok {
			return nil, fmt.Errorf("artifact %d must be an object", i+1)
		}

		var art Artifact
		kind, ok := get[string](a, "kind")
		switch {
		case !ok:
			return nil, inArtifact(i, errKind)
		case kind == nil:
			return nil, inArtifact(i, missing("kind"))
		case !isKind(*kind):
			return nil, inArtifact(i, errKind)
		}
		art.Kind = *kind

		link, ok := get[string](a, "url")
		switch {
		case !ok:
			return nil, inArtifact(i, errURL)
		case link == nil:
			return nil, inArtifact(i, missing("url"))
		case !isWebURL(*link):
			return nil, inArtifact(i, errURL)
		}
		art.URL = *link

		title, ok := get[string](a, "title")
		if !ok {
			return nil, inArtifact(i, errTitle)
		}
		if title != nil {
			art.Title = *title
		}
		out = append(out, art)
	}
	return out, nil
}

// object decodes a JSON object into its raw fields. ok is false for anything
// else, null included.
func object(data []byte) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

// get decodes obj[key]. It returns nil when the key is missing or null, and
// ok false when the value has the wrong JSON type.
func get[T any](obj map[string]json.RawMessage, key string) (val *T, ok bool) {
	raw, found := obj[key]
	if !found {
		return nil, true
	}
	if err := json.Unmarshal(raw, &val); err != nil {
		return nil, false
	}
	return val, true
}

// isSlug matches [a-z0-9-]{1,48}.
func isSlug(s string) bool {
	if s == "" || len(s) > maxDutyLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// isKind matches [a-z_]{1,32}.
func isKind(s string) bool {
	if s == "" || len(s) > maxKindLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || c == '_') {
			return false
		}
	}
	return true
}

// isWebURL accepts an absolute http or https URL with a host.
func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
