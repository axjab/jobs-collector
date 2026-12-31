package config

import (
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
)

// envPrefix is the prefix for environment variables that override config file
// fields. Each top-level Config field is named by its JSON key upper-cased:
// state_dir -> JOBS_COLLECTOR_STATE_DIR, nats_url -> JOBS_COLLECTOR_NATS_URL.
// A variable's value may instead be read from a file named by its _FILE
// companion, e.g. JOBS_COLLECTOR_NATS_URL_FILE.
const envPrefix = "JOBS_COLLECTOR_"

type envValue struct {
	name string
	raw  string
}

// applyEnvOverrides applies JOBS_COLLECTOR_<JSON_KEY> variables over the decoded
// config. Defaults and validation run afterwards, so environment values obey
// the same rules as values from the config file.
func applyEnvOverrides(cfg *Config) error {
	v := reflect.ValueOf(cfg).Elem()
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		key := strings.Split(field.Tag.Get("json"), ",")[0]
		if key == "" || key == "-" {
			continue
		}
		name := envPrefix + strings.ToUpper(key)
		val, err := lookupEnvValue(name)
		if err != nil {
			return err
		}
		if val == nil {
			continue
		}
		if err := setEnvField(v.Field(i), val); err != nil {
			return err
		}
	}
	return nil
}

func lookupEnvValue(name string) (*envValue, error) {
	value, hasValue := os.LookupEnv(name)
	fileVar := name + "_FILE"
	path, hasFile := os.LookupEnv(fileVar)
	if hasValue && hasFile {
		return nil, fmt.Errorf("config: %s and %s are mutually exclusive", name, fileVar)
	}
	if !hasFile {
		if !hasValue {
			return nil, nil
		}
		return &envValue{name: name, raw: value}, nil
	}
	if path == "" {
		return nil, fmt.Errorf("config: %s must be a non-empty file path", fileVar)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %s: %w", fileVar, err)
	}
	return &envValue{name: fileVar, raw: strings.TrimRight(string(data), "\r\n")}, nil
}

func setEnvField(field reflect.Value, val *envValue) error {
	switch field.Kind() {
	case reflect.String:
		field.SetString(val.raw)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(val.raw, 10, field.Type().Bits())
		if err != nil {
			return fmt.Errorf("config: %s must be a base-10 integer", val.name)
		}
		field.SetInt(n)
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(val.raw)
		if err != nil {
			return fmt.Errorf("config: %s must be a boolean", val.name)
		}
		field.SetBool(b)
		return nil
	case reflect.Slice:
		out := reflect.New(field.Type()).Elem()
		if err := decodeStrictJSON(strings.NewReader(val.raw), out.Addr().Interface()); err != nil {
			return fmt.Errorf("config: %s must be a JSON %s: %w", val.name, envJSONKind(field.Type()), err)
		}
		field.Set(out)
		return nil
	default:
		return fmt.Errorf("config: %s cannot override field type %s", val.name, field.Type())
	}
}

func envJSONKind(t reflect.Type) string {
	if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.String {
		return "array of strings"
	}
	return "array"
}
