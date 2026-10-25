package cap

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite docs/cap/cap-v1.schema.json")

const schemaPath = "../../../docs/cap/cap-v1.schema.json"

// schemaOf builds a JSON Schema for a message type from its Go definition.
func schemaOf(t reflect.Type, defs map[string]any) map[string]any {
	switch t.Kind() {
	case reflect.Pointer:
		return schemaOf(t.Elem(), defs)
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{} // raw JSON
		}
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), defs)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), defs)}
	case reflect.Struct:
		name := t.Name()
		if _, done := defs[name]; !done {
			defs[name] = nil // break cycles
			props := map[string]any{}
			var required []string
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				tag := f.Tag.Get("json")
				key, opts, _ := strings.Cut(tag, ",")
				if key == "" || key == "-" {
					continue
				}
				props[key] = schemaOf(f.Type, defs)
				if !strings.Contains(opts, "omitempty") {
					required = append(required, key)
				}
			}
			def := map[string]any{"type": "object", "properties": props}
			if len(required) > 0 {
				def["required"] = required
			}
			defs[name] = def
		}
		return map[string]any{"$ref": "#/$defs/" + name}
	}
	panic("unsupported kind " + t.Kind().String())
}

func generate() []byte {
	defs := map[string]any{}
	messages := map[string]any{
		TypeHello: Hello{}, TypeWelcome: Welcome{}, TypeHeartbeat: Heartbeat{}, TypeDescribe: Describe{},
		TypeReady: Ready{}, TypeTick: Tick{}, TypeCommands: Commands{}, TypeEnd: End{},
	}
	var oneOf []any
	for _, typ := range []string{TypeHello, TypeWelcome, TypeHeartbeat, TypeDescribe, TypeReady, TypeTick, TypeCommands, TypeEnd} {
		ref := schemaOf(reflect.TypeOf(messages[typ]), defs)
		oneOf = append(oneOf, ref)
	}
	// Constrain enumerations the Go types leave as strings.
	enum := func(def, prop string, values ...string) {
		defs[def].(map[string]any)["properties"].(map[string]any)[prop] = map[string]any{"type": "string", "enum": values}
	}
	enum("Hello", "type", TypeHello)
	enum("Welcome", "type", TypeWelcome, TypeError)
	enum("Heartbeat", "type", TypeHeartbeat)
	enum("Describe", "type", TypeDescribe)
	enum("Describe", "sync", "lockstep", "realtime")
	enum("Describe", "observability", "detectors_only", "ground_truth")
	enum("Ready", "type", TypeReady)
	enum("Tick", "type", TypeTick)
	enum("Commands", "type", TypeCommands)
	enum("End", "type", TypeEnd)
	enum("Command", "action", GotoStage, Hold, Release, Extend, SetPlan)
	enum("CommandResult", "status", "accepted", "deferred", "rejected")
	enum("IntersectionTick", "mode", "adapter", "normal", "fallback", "manual", "off")
	schema := map[string]any{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"$id":         "https://xact.co.za/schemas/traffic/cap-v1.schema.json",
		"title":       "Traffic Studio Control Adapter Protocol " + Protocol,
		"description": "Messages between Traffic Studio and external control adapters. Generated from sdk/go/cap; run go test ./sdk/go/cap -update after changing the types.",
		"oneOf":       oneOf,
		"$defs":       defs,
	}
	b, _ := json.MarshalIndent(schema, "", "  ")
	return append(b, '\n')
}

func TestSchemaUpToDate(t *testing.T) {
	want := generate()
	if *update {
		if err := os.WriteFile(schemaPath, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(schemaPath)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("docs/cap/cap-v1.schema.json is out of date: run go test ./sdk/go/cap -update")
	}
}
