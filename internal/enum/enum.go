// Package enum turns the texts the service stores and counts with into the
// values of the document's enums, and back.
package enum

import (
	"encoding/json"

	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// Of is the value of the document's enum that a stored text names. One the
// document lacks is no value, and an answer with it is a 500, not a word the
// document does not have.
func Of[E any](parse func(string) (E, error), text string) E {
	e, _ := parse(text)
	return e
}

// Ptr is Of, nil for nil.
func Ptr[E any](parse func(string) (E, error), text *string) *E {
	if text == nil {
		return nil
	}
	e := Of(parse, *text)
	return &e
}

// All is Of for each of texts; never nil.
func All[E any](parse func(string) (E, error), texts []string) []E {
	out := make([]E, len(texts))
	for i, t := range texts {
		out[i] = Of(parse, t)
	}
	return out
}

// Text is the text of e, nil for nil.
func Text[E interface{ String() string }](e *E) *string {
	if e == nil {
		return nil
	}
	s := (*e).String()
	return &s
}

// Or is what p points to, and the zero value for nil.
func Or[T any](p *T) T {
	if p == nil {
		var none T
		return none
	}
	return *p
}

// JSON is v where the document has any JSON.
func JSON(v any) json.RawMessage {
	raw, err := ojson.Marshal(v)
	if err != nil { // v is made of what was read as JSON or is written as such
		return nil
	}
	return raw
}
