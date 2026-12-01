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
	Start  string         `yaml:"start"`
	Stop   string         `yaml:"stop"`
	Health string         `yaml:"health"`
	Models any            `yaml:"models"`
	Load   string         `yaml:"load"`
	Status *processStatus `yaml:"status"`
	Offer  map[string]any `yaml:"offer"`
	// StartTimeout bounds how long health may fail after start, for engines that load large models before listening.
	StartTimeout string `yaml:"startTimeout"`
	commands     map[string][]string
	modelList    string
	modelValue   string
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
	modelsCommand := ""
	switch models := spec.Models.(type) {
	case nil:
	case string:
		modelsCommand = models
	case map[string]any:
		for key := range models {
			if key != "command" && key != "list" && key != "value" {
				return spec, fmt.Errorf("process.models: unknown key %q", key)
			}
		}
		modelsCommand, _ = models["command"].(string)
		if strings.TrimSpace(modelsCommand) == "" {
			return spec, fmt.Errorf("process.models requires a nonempty command string")
		}
		_, hasList := models["list"]
		_, hasValue := models["value"]
		if !hasList && !hasValue {
			return spec, fmt.Errorf("process.models needs list or value; otherwise write the command as a string")
		}
		// Without list, the command's output is the array itself.
		if hasList {
			if spec.modelList, _ = models["list"].(string); spec.modelList == "" {
				return spec, fmt.Errorf("process.models.list must be a nonempty string")
			}
		}
		if raw, ok := models["value"]; ok {
			if spec.modelValue, _ = raw.(string); spec.modelValue == "" {
				return spec, fmt.Errorf("process.models.value must be a nonempty string")
			}
		}
		for name, path := range map[string]string{"list": spec.modelList, "value": spec.modelValue} {
			if path == "" {
				continue
			}
			for _, key := range strings.Split(path, ".") {
				if key == "" {
					return spec, fmt.Errorf("process.models.%s must be a dotted key path without empty keys", name)
				}
			}
		}
	default:
		return spec, fmt.Errorf("process.models must be a command string or an object with command and list")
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
	for name, value := range map[string]string{"start": spec.Start, "stop": spec.Stop, "models": modelsCommand, "load": spec.Load} {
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
