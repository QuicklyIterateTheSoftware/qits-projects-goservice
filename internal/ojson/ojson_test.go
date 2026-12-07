package ojson

import (
	"encoding/json"
	"testing"
)

func TestMapKeepsOrder(t *testing.T) {
	m := New().Set("b", 1).Set("a", "<x>").Set("b", 2)
	if v, ok := m.Get("b"); !ok || v != 2 {
		t.Fatal(v, ok)
	}
	c := m.Clone().Set("c", nil)
	got, err := Marshal(c)
	if err != nil || string(got) != `{"b":2,"a":"<x>","c":null}` {
		t.Fatal(string(got), err)
	}
	if len(m.Keys()) != 2 {
		t.Fatal(m.Keys())
	}
	if _, err := Marshal(New().Set("x", func() {})); err == nil {
		t.Fatal("a func marshalled")
	}
	if _, err := Marshal(func() {}); err == nil {
		t.Fatal("a func marshalled")
	}
	if _, err := json.Marshal(New().Set("x", make(chan int))); err == nil {
		t.Fatal("a chan marshalled")
	}
}

func TestMembers(t *testing.T) {
	o, err := Members([]byte(` {"z": 1, "a": [1, "x"], "z": null} `))
	if err != nil || len(o) != 2 || o[0].Name != "z" || Kind(o[0].Value) != "null" {
		t.Fatal(o, err)
	}
	if !o.Has("a") || o.Has("q") {
		t.Fatal("has")
	}
	items, ok := Items(o[1].Value)
	if !ok || len(items) != 2 || Kind(items[0]) != "number" {
		t.Fatal(items, ok)
	}
	if s, ok := Text(items[1]); !ok || s != "x" {
		t.Fatal(s, ok)
	}
	if _, ok := Text(items[0]); ok {
		t.Fatal("a number is no text")
	}
	if _, ok := Items(items[0]); ok {
		t.Fatal("a number is no array")
	}
	if _, err := Members([]byte(`[1]`)); err != ErrNotObject {
		t.Fatal(err)
	}
	if _, err := Members([]byte(`{`)); err == nil || err == ErrNotObject {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{`true`: "bool", `{}`: "object", ``: "", `"s"`: "string"} {
		if Kind(json.RawMessage(raw)) != want {
			t.Fatal(raw)
		}
	}
	if Compact(json.RawMessage(`{ "a" : 1 }`)) != `{"a":1}` || Compact(json.RawMessage(`{`)) != `{` {
		t.Fatal("compact")
	}
}

func TestFields(t *testing.T) {
	for _, empty := range []string{"", " null "} {
		if f, err := Fields([]byte(empty)); f != nil || err != nil {
			t.Fatal(empty, f, err)
		}
	}
	f, err := Fields([]byte(`{"a":"x","b":1.5,"c":true,"d":null}`))
	if err != nil || *f["a"] != "x" || *f["b"] != "1.5" || *f["c"] != "true" || f["d"] != nil || len(f) != 4 {
		t.Fatal(f, err)
	}
	for _, bad := range []string{`[1]`, `{"a":{}}`, `{"a":[]}`} {
		if _, err := Fields([]byte(bad)); err != ErrNotObject {
			t.Fatal(bad, err)
		}
	}
	if _, err := Fields([]byte(`{`)); err == nil || err == ErrNotObject {
		t.Fatal(err)
	}
}
