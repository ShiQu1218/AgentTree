package plugin

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// Shared by declarative process and PTY templates; expand only after argv splitting.
var placeholder = regexp.MustCompile(`\{([^{}]+)\}`)

func ValidateTemplate(value string, typ graph.Type) error {
	if json.Valid([]byte(value)) && (strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")) {
		_, err := transformJSON(value, func(v string) (string, error) { return v, ValidateTemplate(v, typ) })
		return err
	}

	for _, m := range placeholder.FindAllStringSubmatch(value, -1) {
		parts := strings.Split(m[1], ".")
		valid := false
		if len(parts) == 2 && parts[0] == "field" {
			for _, f := range typ.Fields {
				if f.Name == parts[1] {
					valid = true
				}
			}
		}
		if len(parts) == 3 && parts[0] == "input" && parts[2] != "" {
			_, valid = typ.Input(parts[1])
		}
		if !valid {
			return fmt.Errorf("unknown placeholder {%s}", m[1])
		}
	}
	return nil
}

// ExpandTemplate reports any empty placeholder so callers can drop an argv or env entry.
func ExpandTemplate(value string, r resolve.Request) (string, bool) {
	if json.Valid([]byte(value)) && (strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")) {
		missing := false
		result, _ := transformJSON(value, func(v string) (string, error) {
			expanded, empty := ExpandTemplate(v, r)
			missing = missing || empty
			return expanded, nil
		})
		return result, missing
	}

	missing := false
	expanded := placeholder.ReplaceAllStringFunc(value, func(match string) string {
		parts := strings.Split(match[1:len(match)-1], ".")
		var v any
		if len(parts) == 2 && parts[0] == "field" {
			v = r.Node.Fields[parts[1]]
			if v == nil {
				for _, f := range r.Type.Fields {
					if f.Name == parts[1] {
						v = f.Default
						break
					}
				}
			}
		}
		if len(parts) == 3 && parts[0] == "input" {
			for _, input := range r.Inputs[parts[1]] {
				var offer map[string]any
				if json.Unmarshal(input.Offer, &offer) == nil && offer[parts[2]] != nil {
					v = offer[parts[2]]
					break
				}
			}
		}
		result := ""
		if v != nil {
			switch v.(type) {
			case string, bool, float64, int:
				result = fmt.Sprint(v)
			}
		}
		if result == "" {
			missing = true
		}
		return result
	})
	return expanded, missing
}

// Parse JSON before expanding strings and keys so offer values cannot inject configuration.
func transformJSON(value string, replace func(string) (string, error)) (string, error) {
	var decoded any
	dec := json.NewDecoder(strings.NewReader(value))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return "", err
	}
	var walk func(any) (any, error)
	walk = func(v any) (any, error) {
		switch v := v.(type) {
		case string:
			return replace(v)
		case map[string]any:
			result := map[string]any{}
			for key, child := range v {
				name, err := replace(key)
				if err != nil {
					return nil, err
				}
				out, err := walk(child)
				if err != nil {
					return nil, err
				}
				result[name] = out
			}
			return result, nil
		case []any:
			for i, child := range v {
				out, err := walk(child)
				if err != nil {
					return nil, err
				}
				v[i] = out
			}
		}
		return v, nil
	}
	out, err := walk(decoded)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(out)
	return string(raw), err
}
