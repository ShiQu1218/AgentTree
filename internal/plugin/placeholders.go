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
		if !found {
			expansionErr = fmt.Errorf("no value for placeholder %s", token)
			return ""
		}
		switch v.(type) {
		case string, bool, float64, int:
			return fmt.Sprint(v)
		default:
			expansionErr = fmt.Errorf("placeholder %s needs a scalar value", token)
			return ""
		}
	})
	if strings.ContainsRune(result, 0) {
		return "", fmt.Errorf("expanded value contains NUL")
	}
	return result, expansionErr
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
	return args, nil
}
