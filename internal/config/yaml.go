package config

import (
	"bytes"
	"encoding/json"
	"errors"

	"go.yaml.in/yaml/v4"
)

// decodeStrictYAML parses exactly one YAML document with duplicate-key
// rejection, normalizes its mappings to string keys, and routes the resulting
// JSON through decodeStrictJSON so YAML and JSON share one strict schema.
func decodeStrictYAML(data []byte, out any) error {
	var value any
	if err := yaml.Load(data, &value, yaml.WithUniqueKeys()); err != nil {
		return err
	}
	normalized, err := normalizeYAML(value)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	return decodeStrictJSON(bytes.NewReader(raw), out)
}

func normalizeYAML(value any) (any, error) {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, elem := range v {
			n, err := normalizeYAML(elem)
			if err != nil {
				return nil, err
			}
			out[k] = n
		}
		return out, nil
	case map[any]any:
		out := make(map[string]any, len(v))
		for k, elem := range v {
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("yaml mapping keys must be strings")
			}
			n, err := normalizeYAML(elem)
			if err != nil {
				return nil, err
			}
			out[key] = n
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			n, err := normalizeYAML(elem)
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	default:
		return value, nil
	}
}
