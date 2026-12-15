package config

import (
	"encoding/json"
	"reflect"
	"strings"
)

// A Key is a key of a stanza or of the file: its name, the type of its
// value, what it is for, and its value in what it was read from, if it
// has one.
type Key struct {
	Name, Type, Doc, Value string
}

// Keys returns the keys of v, a pointer to a struct: its fields that
// have a json name and a doc tag, in order, with their values.  only,
// if not nil, says which of them to return.
func Keys(v any, only func(name string) bool) []Key {
	rv := reflect.ValueOf(v).Elem()
	var keys []Key
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Type().Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		doc := f.Tag.Get("doc")
		if name == "" || name == "-" || doc == "" || (only != nil && !only(name)) {
			continue
		}
		k := Key{Name: name, Type: typeName(f.Type), Doc: doc}
		if fv := rv.Field(i); !fv.IsZero() {
			b, _ := json.Marshal(fv.Interface())
			k.Value = string(b)
		}
		keys = append(keys, k)
	}
	return keys
}

func typeName(t reflect.Type) string {
	switch {
	case t == reflect.TypeOf(Duration(0)):
		return "duration"
	case t.Kind() == reflect.Slice:
		return "list of " + typeName(t.Elem())
	case t.Kind() == reflect.Int, t.Kind() == reflect.Int64:
		return "integer"
	}
	return t.Kind().String()
}

// Value is the JSON of a value given on a command line: the text itself
// if it is JSON (true, 4, "x", ["a"]), else the text as a string, so
// that paths and durations need no quotes.
func Value(s string) json.RawMessage {
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(s)
	return b
}
