package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
)

// EnvPrefix is the prefix for environment variables that override JSON config
// fields. Each top-level Config field is named by its JSON key upper-cased:
// state_dir -> JOBS_INGRESS_STATE_DIR, nats_url -> JOBS_INGRESS_NATS_URL.
// A variable's value may instead be read from a file named by its _FILE
// companion, e.g. JOBS_INGRESS_NATS_URL_FILE.
const EnvPrefix = "JOBS_INGRESS_"

// applyEnvOverrides applies JOBS_INGRESS_<JSON_KEY> variables over the decoded
// config. Defaults and validation run afterwards, so environment values obey
// the same rules as values from the JSON file.
func applyEnvOverrides(cfg *Config) error {
	v := reflect.ValueOf(cfg).Elem()
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		key := strings.Split(field.Tag.Get("json"), ",")[0]
		if key == "" || key == "-" {
			continue
		}
		name := EnvPrefix + strings.ToUpper(key)
		raw, source, ok, err := lookupEnvValue(name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := setEnvField(v.Field(i), source, raw); err != nil {
			return err
		}
	}
	return nil
}

func lookupEnvValue(name string) (string, string, bool, error) {
	value, hasValue := os.LookupEnv(name)
	fileVar := name + "_FILE"
	path, hasFile := os.LookupEnv(fileVar)
	if hasValue && hasFile {
		return "", "", false, fmt.Errorf("config: %s and %s are mutually exclusive", name, fileVar)
	}
	if !hasFile {
		return value, name, hasValue, nil
	}
	if path == "" {
		return "", "", false, fmt.Errorf("config: %s must be a non-empty file path", fileVar)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", false, fmt.Errorf("config: %s: %w", fileVar, err)
	}
	return strings.TrimRight(string(data), "\r\n"), fileVar, true, nil
}

func setEnvField(field reflect.Value, name, raw string) error {
	switch field.Kind() {
	case reflect.String:
		field.SetString(raw)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, field.Type().Bits())
		if err != nil {
			return fmt.Errorf("config: %s must be a base-10 integer", name)
		}
		field.SetInt(n)
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("config: %s must be a boolean", name)
		}
		field.SetBool(b)
		return nil
	case reflect.Slice:
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		out := reflect.New(field.Type()).Elem()
		if err := dec.Decode(out.Addr().Interface()); err != nil {
			return fmt.Errorf("config: %s must be a JSON %s: %v", name, envJSONKind(field.Type()), err)
		}
		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			return fmt.Errorf("config: %s must contain a single JSON value", name)
		}
		field.Set(out)
		return nil
	default:
		return fmt.Errorf("config: %s cannot override field type %s", name, field.Type())
	}
}

func envJSONKind(t reflect.Type) string {
	if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.String {
		return "array of strings"
	}
	return "array"
}
