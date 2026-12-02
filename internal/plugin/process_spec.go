package plugin

import (
	"bytes"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"gopkg.in/yaml.v3"
)

type processSpec struct {
	Start  string `yaml:"start"`
	Stop   string `yaml:"stop"`
	Health string `yaml:"health"`
	Models any    `yaml:"models"`
	Load   string `yaml:"load"`
	// Loaded lists the models the engine already holds, so load is skipped (or its failure forgiven) when match is among them.
	Loaded any `yaml:"loaded"`
	// Unload frees a model this node loaded itself, when the node is turned off or its load command changes.
	Unload string         `yaml:"unload"`
	Status *processStatus `yaml:"status"`
	Offer  map[string]any `yaml:"offer"`
	// StartTimeout bounds how long health may fail after start, for engines that load large models before listening.
	StartTimeout string `yaml:"startTimeout"`
	commands     map[string][]string
	models       listSpec
	loaded       listSpec
	startTimeout time.Duration
}

const (
	defaultStartTimeout = 120 * time.Second
	maxStartTimeout     = time.Hour
)

type processStatus struct {
	URL string `yaml:"url"`
	// shortcut: rows map labels to scalar dotted JSON keys; add expressions only for a concrete engine.
	Rows map[string]string `yaml:"rows"`
}

func parseProcess(raw map[string]any, typ graph.Type) (processSpec, error) {
	var spec processSpec
	data, err := yaml.Marshal(raw)
	if err != nil {
		return spec, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err = dec.Decode(&spec); err != nil {
		return spec, err
	}
	if spec.Start == "" || spec.Health == "" {
		return spec, fmt.Errorf("process.start and process.health are required")
	}
	if spec.models, err = parseList("models", spec.Models, false); err != nil {
		return spec, err
	}
	if spec.loaded, err = parseList("loaded", spec.Loaded, true); err != nil {
		return spec, err
	}
	if spec.loaded.command != "" {
		if spec.Load == "" {
			return spec, fmt.Errorf("process.loaded needs process.load")
		}
		if err = ValidatePlaceholders(spec.loaded.match, typ); err != nil {
			return spec, fmt.Errorf("process.loaded.match: %w", err)
		}
	}
	if spec.Unload != "" && spec.Load == "" {
		return spec, fmt.Errorf("process.unload needs process.load")
	}
	spec.startTimeout = defaultStartTimeout
	if spec.StartTimeout != "" {
		if spec.startTimeout, err = time.ParseDuration(spec.StartTimeout); err != nil || spec.startTimeout < time.Second || spec.startTimeout > maxStartTimeout {
			return spec, fmt.Errorf("process.startTimeout must be a duration from 1s to %s, such as 30m", maxStartTimeout)
		}
	}
	for _, f := range typ.Fields {
		if f.Name == "enabled" && f.Widget != graph.WidgetToggle {
			return spec, fmt.Errorf("process field enabled must be a toggle")
		}
	}
	spec.commands = map[string][]string{}
	for name, value := range map[string]string{"start": spec.Start, "stop": spec.Stop, "models": spec.models.command, "load": spec.Load, "loaded": spec.loaded.command, "unload": spec.Unload} {
		if value == "" {
			continue
		}
		if err = ValidatePlaceholders(value, typ); err != nil {
			return spec, fmt.Errorf("process.%s: %w", name, err)
		}
		spec.commands[name], err = SplitCommand(value)
		if err != nil {
			return spec, fmt.Errorf("process.%s: %w", name, err)
		}
	}
	for port, value := range spec.Offer {
		if _, ok := typ.Output(port); !ok {
			return spec, fmt.Errorf("process.offer: unknown output %q", port)
		}
		if err = validateTemplate(value, typ); err != nil {
			return spec, err
		}
	}
	urls := []string{spec.Health}
	if spec.Status != nil {
		urls = append(urls, spec.Status.URL)
		if p, ok := typ.Output("status"); !ok || p.Type != "status" {
			return spec, fmt.Errorf("process.status needs a status output")
		}
	}
	for _, rawURL := range urls {
		if err = ValidatePlaceholders(rawURL, typ); err != nil {
			return spec, err
		}
		// Only paths and queries may be templated; the destination is fixed at load time.
		u, parseErr := url.Parse(rawURL)
		if parseErr != nil || u == nil || strings.Contains(u.Host, "{") {
			return spec, fmt.Errorf("process URL must have a fixed loopback host")
		}
		if err = loopbackURL(rawURL); err != nil {
			return spec, err
		}
	}
	return spec, nil
}

// listSpec reads a JSON list printed by command; list and value are dotted key paths.
type listSpec struct{ command, list, value, match string }

func parseList(name string, raw any, withMatch bool) (listSpec, error) {
	var spec listSpec
	switch v := raw.(type) {
	case nil:
		return spec, nil
	case string:
		if withMatch {
			return spec, fmt.Errorf("process.%s must be an object with command and match", name)
		}
		spec.command = v
		return spec, nil
	case map[string]any:
		for key := range v {
			if key != "command" && key != "list" && key != "value" && (key != "match" || !withMatch) {
				return spec, fmt.Errorf("process.%s: unknown key %q", name, key)
			}
		}
		spec.command, _ = v["command"].(string)
		if strings.TrimSpace(spec.command) == "" {
			return spec, fmt.Errorf("process.%s requires a nonempty command string", name)
		}
		_, hasList := v["list"]
		_, hasValue := v["value"]
		if !withMatch && !hasList && !hasValue {
			return spec, fmt.Errorf("process.%s needs list or value; otherwise write the command as a string", name)
		}
		if withMatch {
			if spec.match, _ = v["match"].(string); spec.match == "" {
				return spec, fmt.Errorf("process.%s.match must be a nonempty string", name)
			}
		}
		// Without list, the command's output is the array itself.
		if hasList {
			if spec.list, _ = v["list"].(string); spec.list == "" {
				return spec, fmt.Errorf("process.%s.list must be a nonempty string", name)
			}
		}
		if hasValue {
			if spec.value, _ = v["value"].(string); spec.value == "" {
				return spec, fmt.Errorf("process.%s.value must be a nonempty string", name)
			}
		}
		for key, path := range map[string]string{"list": spec.list, "value": spec.value} {
			if path == "" {
				continue
			}
			for _, part := range strings.Split(path, ".") {
				if part == "" {
					return spec, fmt.Errorf("process.%s.%s must be a dotted key path without empty keys", name, key)
				}
			}
		}
		return spec, nil
	default:
		return spec, fmt.Errorf("process.%s must be a command string or an object with command and list", name)
	}
}

func validateTemplate(v any, typ graph.Type) error {
	switch v := v.(type) {
	case string:
		return ValidatePlaceholders(v, typ)
	case map[string]any:
		for _, item := range v {
			if err := validateTemplate(item, typ); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := validateTemplate(item, typ); err != nil {
				return err
			}
		}
	}
	return nil
}

func loopbackURL(raw string) error {
	// shortcut: hosts are literal loopback IPs; add localhost only with a loopback-pinned dialer.
	u, err := url.Parse(raw)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.Fragment == "" {
		ip := net.ParseIP(u.Hostname())
		if ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("process URL %q must be HTTP(S) on a loopback IP without credentials or fragment", raw)
}
