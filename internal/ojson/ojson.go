// Package ojson keeps JSON object members in order, as Jackson does: a Map
// writes its keys in the order they were set, and Members reads an object's
// members in the order they were sent.
package ojson

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Map is a JSON object that keeps the order its keys were set in.
type Map struct {
	keys []string
	vals map[string]any
}

// New is an empty Map.
func New() *Map { return &Map{vals: map[string]any{}} }

// Set sets k to v; a new key goes last, a known key keeps its place.
func (m *Map) Set(k string, v any) *Map {
	if _, ok := m.vals[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.vals[k] = v
	return m
}

// Get is the value of k.
func (m *Map) Get(k string) (any, bool) {
	v, ok := m.vals[k]
	return v, ok
}

// Keys are the keys in order.
func (m *Map) Keys() []string { return append([]string(nil), m.keys...) }

// Clone is a shallow copy.
func (m *Map) Clone() *Map {
	out := New()
	for _, k := range m.keys {
		out.Set(k, m.vals[k])
	}
	return out
}

// MarshalJSON writes the members in order.
func (m *Map) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range m.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := encode(&buf, k); err != nil {
			return nil, err
		}
		buf.WriteByte(':')
		if err := encode(&buf, m.vals[k]); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func encode(buf *bytes.Buffer, v any) error {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	buf.Truncate(buf.Len() - 1) // the encoder's newline
	return nil
}

// Marshal writes v as JSON without escaping <, > and &, as Jackson does.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encode(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Member is one member of a JSON object.
type Member struct {
	Name  string
	Value json.RawMessage
}

// ErrNotObject: the JSON is not an object.
var ErrNotObject = errors.New("not a JSON object")

// Object is a JSON object's members in the order they were sent. A name sent
// twice keeps its first place and its last value, as Jackson's ObjectNode.
type Object []Member

// Members reads raw as an object; ErrNotObject when it is valid JSON but no
// object, another error when it is no JSON.
func Members(raw []byte) (Object, error) {
	raw = bytes.TrimSpace(raw)
	if !json.Valid(raw) {
		return nil, errors.New("invalid JSON")
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, ErrNotObject
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var out Object
	at := map[string]int{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := tok.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if i, ok := at[name]; ok {
			out[i].Value = v
			continue
		}
		at[name] = len(out)
		out = append(out, Member{Name: name, Value: v})
	}
	return out, nil
}

// Has is true when the object names k.
func (o Object) Has(k string) bool {
	_, ok := o.Get(k)
	return ok
}

// Get is the raw value of k.
func (o Object) Get(k string) (json.RawMessage, bool) {
	for _, m := range o {
		if m.Name == k {
			return m.Value, true
		}
	}
	return nil, false
}

// Kind is the JSON type of a raw value: "null", "string", "number", "bool",
// "array", "object", or "" when absent.
func Kind(v json.RawMessage) string {
	v = bytes.TrimSpace(v)
	if len(v) == 0 {
		return ""
	}
	switch v[0] {
	case 'n':
		return "null"
	case '"':
		return "string"
	case 't', 'f':
		return "bool"
	case '[':
		return "array"
	case '{':
		return "object"
	}
	return "number"
}

// Text is the string a raw value holds; ok is false when it is no string.
func Text(v json.RawMessage) (string, bool) {
	if Kind(v) != "string" {
		return "", false
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", false
	}
	return s, true
}

// Items are the elements of a JSON array; ok is false when it is no array.
func Items(v json.RawMessage) ([]json.RawMessage, bool) {
	if Kind(v) != "array" {
		return nil, false
	}
	var out []json.RawMessage
	if err := json.Unmarshal(v, &out); err != nil {
		return nil, false
	}
	return out, true
}

// Compact is v without insignificant whitespace, as Jackson's toString of a
// node writes it.
func Compact(v json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, v); err != nil {
		return string(v)
	}
	return buf.String()
}

// Fields reads a body as Jackson binds it to a record of strings: an empty
// or null body is nil; a string, number or boolean member is its text, a
// null member nil. ErrNotObject when the body is no object or a member is
// an object or an array; another error when it is no JSON.
func Fields(raw []byte) (map[string]*string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	obj, err := Members(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*string, len(obj))
	for _, m := range obj {
		switch Kind(m.Value) {
		case "null":
			out[m.Name] = nil
		case "string":
			t, _ := Text(m.Value)
			out[m.Name] = &t
		case "number", "bool":
			t := string(bytes.TrimSpace(m.Value))
			out[m.Name] = &t
		default:
			return nil, ErrNotObject
		}
	}
	return out, nil
}
