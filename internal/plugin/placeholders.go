package plugin

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// Placeholder matching follows RaspAgent's engines/placeholders.go.
var placeholder = regexp.MustCompile(`\{([^{}]+)\}`)

// ValidatePlaceholders checks field names and input ports at manifest load time.
// Input offer keys have no declared schema; they are checked during expansion.
func ValidatePlaceholders(value string, typ graph.Type) error {
	if json.Valid([]byte(value)) && (strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")) {
		_, err := transformJSON(value, func(v string) (string, error) { return v, ValidatePlaceholders(v, typ) })
		return err
	}
	for _, match := range placeholder.FindAllStringSubmatch(value, -1) {
		parts := strings.Split(match[1], ".")
		valid := false
		if len(parts) == 2 && parts[0] == "field" {
			for _, f := range typ.Fields {
				valid = valid || f.Name == parts[1]
			}
		}
		if len(parts) >= 3 && parts[0] == "input" {
			_, valid = typ.Input(parts[1])
			for _, key := range parts[2:] {
				valid = valid && key != ""
			}
		}
		if !valid {
			return fmt.Errorf("unknown placeholder %s", match[0])
		}
	}
	return nil
}

// SplitCommand splits quotes and whitespace without interpreting shell syntax.
// Backslashes are literal, including in Windows paths. Quote with the other
// quote character when an argument needs a literal quote.
func SplitCommand(command string) ([]string, error) {
	if strings.ContainsRune(command, 0) {
		return nil, fmt.Errorf("command contains NUL")
	}
	var args []string
	var word strings.Builder
	var quote rune
	started := false
	for _, r := range command {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			started = true
		case unicode.IsSpace(r):
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unclosed quote in command")
	}
	if started {
		args = append(args, word.String())
	}
	if len(args) == 0 || args[0] == "" {
		return nil, fmt.Errorf("command must name a program")
	}
	return args, nil
}

// ExpandPlaceholders substitutes values once; inserted text is never parsed.
func ExpandPlaceholders(value string, r resolve.Request) (string, error) {
	result, _, err := expandPlaceholders(value, r, false)
	return result, err
}

// ExpandOptionalPlaceholders uses the same parser, treating missing or empty values
// as an omitted PTY argument/env entry. Non-scalars and NUL remain errors.
func ExpandOptionalPlaceholders(value string, r resolve.Request) (string, bool, error) {
	if json.Valid([]byte(value)) && (strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")) {
		empty := false
		result, err := transformJSON(value, func(v string) (string, error) {
			expanded, missing, err := expandPlaceholders(v, r, true)
			empty = empty || missing
			return expanded, err
		})
		return result, empty, err
	}
	return expandPlaceholders(value, r, true)
}

func expandPlaceholders(value string, r resolve.Request, optional bool) (string, bool, error) {
	empty := false
	var expansionErr error
	result := placeholder.ReplaceAllStringFunc(value, func(token string) string {
		parts := strings.Split(token[1:len(token)-1], ".")
		var v any
		found := false
		if len(parts) == 2 && parts[0] == "field" {
			v, found = r.Node.Fields[parts[1]]
			if !found {
				for _, f := range r.Type.Fields {
					if f.Name == parts[1] {
						v = f.Default
						found = true
						break
					}
				}
			}
			if found && v == nil {
				v = ""
			}
		} else if len(parts) >= 3 && parts[0] == "input" {
			// shortcut: placeholders use the first wire; add indexed syntax if a plugin needs many-input selection.
			wires := r.Inputs[parts[1]]
			if len(wires) > 0 && len(wires[0].Offer) > 0 {
				if json.Unmarshal(wires[0].Offer, &v) == nil {
					found = true
					for _, key := range parts[2:] {
						object, ok := v.(map[string]any)
						if !ok {
							found = false
							break
						}
						v, found = object[key]
						if !found {
							break
						}
					}
				}
			}
		}
		if !found || (optional && v == nil) {
			if optional {
				empty = true
			} else {
				expansionErr = fmt.Errorf("no value for placeholder %s", token)
			}
			return ""
		}
		switch v.(type) {
		case string, bool, float64, int:
			result := fmt.Sprint(v)
			empty = empty || result == ""
			return result
		default:
			expansionErr = fmt.Errorf("placeholder %s needs a scalar value", token)
			return ""
		}
	})
	if strings.ContainsRune(result, 0) {
		return "", empty, fmt.Errorf("expanded value contains NUL")
	}
	return result, empty, expansionErr
}

// requireFields refuses a command whose {field.name} placeholders are empty, so an
// unset choice is never passed to an engine, which may treat "" as "pick for me".
func requireFields(command []string, r resolve.Request) error {
	for _, arg := range command {
		for _, match := range placeholder.FindAllStringSubmatch(arg, -1) {
			parts := strings.Split(match[1], ".")
			if len(parts) != 2 || parts[0] != "field" {
				continue
			}
			if value, err := ExpandPlaceholders(match[0], r); err != nil || strings.TrimSpace(value) == "" {
				label := parts[1]
				for _, f := range r.Type.Fields {
					if f.Name == parts[1] && f.Label != "" {
						label = f.Label
					}
				}
				return fmt.Errorf("Choose %s before starting.", label)
			}
		}
	}
	return nil
}

// ExpandCommand operates on already split arguments, never a shell command.
func ExpandCommand(command []string, r resolve.Request) ([]string, error) {
	args := make([]string, len(command))
	for i, arg := range command {
		value, err := ExpandPlaceholders(arg, r)
		if err != nil {
			return nil, err
		}
		args[i] = value
	}
	// A program path pasted with Windows "Copy as path" arrives wrapped in quotes.
	if len(args) > 0 {
		args[0] = strings.Trim(strings.TrimSpace(args[0]), `"`)
	}
	return args, nil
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
