// Package adapter holds neutral helpers shared by the agent adapters.
package adapter

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Fields is a JSON object read leniently: a field of another type than
// expected reads as empty, never as an error.
type Fields map[string]json.RawMessage

// Str returns a field as text: a string as it is, a number or a boolean as
// written, anything else as "". Newlines become spaces, so a value fits a
// tmux option and a flag.
func (f Fields) Str(key string) string {
	raw, ok := f[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t := strings.TrimSpace(string(raw))
		if t == "" || t == "null" || t[0] == '{' || t[0] == '[' || t[0] == '"' {
			return ""
		}
		s = t
	}
	return strings.ReplaceAll(s, "\n", " ")
}

// RawStr returns a string field as it is, newlines kept; "" for another type.
func (f Fields) RawStr(key string) string {
	var s string
	if raw, ok := f[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// Num returns an integer field; ok is false when absent or not an integer.
func (f Fields) Num(key string) (int, bool) {
	s := f.Str(key)
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

// Obj returns a nested JSON object field; nil when absent or not an object.
func (f Fields) Obj(key string) Fields {
	var o Fields
	if raw, ok := f[key]; ok {
		_ = json.Unmarshal(raw, &o)
	}
	return o
}

// Bool returns a boolean field; ok is false when absent or not a boolean.
func (f Fields) Bool(key string) (val, ok bool) {
	raw, exists := f[key]
	if !exists {
		return false, false
	}
	if err := json.Unmarshal(raw, &val); err != nil {
		return false, false
	}
	return val, true
}

// Question returns the first question in a "questions" array field.
func (f Fields) Question() string {
	var qs []Fields
	if raw, ok := f["questions"]; ok {
		_ = json.Unmarshal(raw, &qs)
	}
	if len(qs) == 0 {
		return ""
	}
	return qs[0].Str("question")
}
