package mcp

import "encoding/json"

// args is the decoded `arguments` object of a tools/call. Clients differ on
// what they name things, so every accessor takes a list of acceptable keys and
// returns the first one present.
type args map[string]any

func (a args) str(keys ...string) string {
	for _, key := range keys {
		switch v := a[key].(type) {
		case string:
			if v != "" {
				return v
			}
		case json.Number:
			return v.String()
		}
	}
	return ""
}

func (a args) integer(key string, fallback int) int {
	switch v := a[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if parsed, err := v.Int64(); err == nil {
			return int(parsed)
		}
	}
	return fallback
}

func (a args) strings(key string) []string {
	raw, ok := a[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, isString := item.(string); isString {
			out = append(out, s)
		}
	}
	return out
}
