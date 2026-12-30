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
		raw, ok := os.LookupEnv(name)
		if !ok {
			continue
		}
		if err := setEnvField(v.Field(i), name, raw); err != nil {
			return err
		}
	}
	return nil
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
