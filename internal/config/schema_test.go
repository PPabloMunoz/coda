package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// TestSchemaMatchesConfigTags keeps config.schema.json (editor aid)
// from drifting away from the Config struct: its properties must be
// exactly the yaml keys, with no additional properties allowed.
func TestSchemaMatchesConfigTags(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config.schema.json"))
	if err != nil {
		t.Fatalf("read config.schema.json: %v", err)
	}
	var schema struct {
		Properties           map[string]json.RawMessage `json:"properties"`
		AdditionalProperties bool                       `json:"additionalProperties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse config.schema.json: %v", err)
	}
	if schema.AdditionalProperties {
		t.Error("config.schema.json allows additional properties, want false (strict decode rejects unknown keys)")
	}

	want := map[string]bool{}
	typ := reflect.TypeOf(Config{})
	for i := range typ.NumField() {
		name := strings.Split(typ.Field(i).Tag.Get("yaml"), ",")[0]
		if name == "" || name == "-" {
			t.Errorf("field %s has no yaml key", typ.Field(i).Name)
			continue
		}
		want[name] = true
	}
	for name := range schema.Properties {
		if !want[name] {
			t.Errorf("config.schema.json has property %q with no yaml tag on Config", name)
		}
	}
	for name := range want {
		if _, ok := schema.Properties[name]; !ok {
			t.Errorf("Config yaml key %q is missing from config.schema.json properties", name)
		}
	}
}

// TestDefaultConfigTemplateParsesToDefaults keeps the first-run
// template and DefaultConfig in sync: strictly decoding the template
// must yield exactly DefaultConfig.
func TestDefaultConfigTemplateParsesToDefaults(t *testing.T) {
	dec := yaml.NewDecoder(bytes.NewReader([]byte(defaultConfigTemplate)))
	dec.KnownFields(true)
	var conf Config
	if err := dec.Decode(&conf); err != nil {
		t.Fatalf("strict-decode defaultConfigTemplate: %v", err)
	}
	if !reflect.DeepEqual(conf, DefaultConfig) {
		t.Errorf("template decodes to %+v, want DefaultConfig %+v", conf, DefaultConfig)
	}
	if !strings.HasPrefix(defaultConfigTemplate, "# yaml-language-server: $schema=https://raw.githubusercontent.com/PPabloMunoz/coda/main/config.schema.json") {
		t.Error("defaultConfigTemplate must start with the yaml-language-server $schema directive")
	}
}
