package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

// Refusals are an operation's answers for the statuses an *HTTPError may have.
type Refusals[A any] map[int]func(apigen.Refusal) A

// Of is the answer of an operation that ended in err. A status
// docs/openapi.yml does not have for the operation is a 500: it has to name it
// first.
func (rs Refusals[A]) Of(answer A, err error) (A, error) {
	var he *HTTPError
	if errors.As(err, &he) && rs[he.Status] != nil {
		return rs[he.Status](he.refusal()), nil
	}
	return answer, err
}

// Failed is the 500 for an error that is no answer: it names no detail, which
// goes to the log, with the method and path of r. When r's own caller went away
// and err is that cancellation, nothing is broken, so it is logged at debug
// (qits-4773). A call beneath that was cancelled or timed out while the caller
// waits stays an error.
func Failed(log *slog.Logger) func(r *http.Request, err error) any {
	return func(r *http.Request, err error) any {
		if log != nil {
			method, path, write := "", "", log.Error
			if r != nil {
				method, path = r.Method, r.URL.Path
				if errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled) {
					write = log.Debug
				}
			}
			write("a request failed", "method", method, "path", path, "error", err)
		}
		return apigen.Refusal{Message: "Internal Server Error"}
	}
}

// Body reads a call's body, whose Body function read is, at most MaxBody bytes:
// none is one without members, a larger one is a 413, and one that is not JSON
// of its shape a 400.
func Body[T any](read func(limit int64) (T, error)) (T, error) {
	v, err := read(MaxBody)
	var wrong *json.UnmarshalTypeError
	switch refused := unread(err); {
	case err == nil, errors.Is(err, io.EOF):
		return v, nil
	case refused != nil:
		return v, refused
	case errors.As(err, &wrong):
		err = shown(wrong)
	}
	return v, Errorf(http.StatusBadRequest, "The request body is not valid JSON: %v", err)
}

// BodyOr is Body with one refusal for every body that is not JSON of its shape.
func BodyOr[T any](read func(limit int64) (T, error), refusal string) (T, error) {
	v, err := read(MaxBody)
	switch refused := unread(err); {
	case err == nil, errors.Is(err, io.EOF):
		return v, nil
	case refused != nil:
		return v, refused
	}
	return v, Errorf(http.StatusBadRequest, "%s", refusal)
}

// notJSON stands for a body that is no JSON: an object that breaks off.
// RawBody's callers read the body themselves and refuse it in their own words,
// which quote nothing of it.
var notJSON = json.RawMessage("{")

// RawBody is the body of a call whose operation reads its members itself; nil
// for none.
func RawBody(read func(limit int64) (json.RawMessage, error)) (json.RawMessage, error) {
	raw, err := read(MaxBody)
	switch refused := unread(err); {
	case errors.Is(err, io.EOF):
		return nil, nil
	case refused != nil:
		return nil, refused
	case err != nil:
		return notJSON, nil
	}
	return raw, nil
}

// unread is the refusal of a body that is too large or could not be read, nil
// for any other error.
func unread(err error) error {
	var tooLarge *http.MaxBytesError
	var syntax *json.SyntaxError
	var wrong *json.UnmarshalTypeError
	switch {
	case err == nil, errors.Is(err, io.EOF), errors.As(err, &syntax), errors.As(err, &wrong):
		return nil
	case errors.As(err, &tooLarge):
		return Errorf(http.StatusRequestEntityTooLarge, "The request body is larger than %d bytes.", MaxBody)
	}
	return Errorf(http.StatusBadRequest, "The request body could not be read: %v", err)
}

// bodyNames are the names callers know the bodies by, from the message of a
// member of another type.
var bodyNames = map[string]string{
	"CapabilityReportRequest": "agentconfig.CapabilityReport", "CatalogEntryRequest": "agentconfig.EntryRequest",
	"CreateProjectRequest": "projects.CreateRequest", "HarnessCapabilityReport": "agentconfig.HarnessReport",
	"McpAttachmentRequest": "agentconfig.AttachmentRequest", "NewAttachment": "refinement.image", "NewDesign": "refinement.newDesign",
	"SaveRequest": "refinement.draftWrite", "SurfaceUpdateRequest": "agentconfig.SurfaceRequest", "UpdateDesign": "refinement.designUpdate",
}

func shown(wrong *json.UnmarshalTypeError) error {
	_, name, _ := strings.Cut(bodyNames[wrong.Struct], ".")
	text := strings.Replace(wrong.Error(), " "+wrong.Struct+".", " "+name+".", 1)
	return errors.New(goType.ReplaceAllStringFunc(text, func(t string) string {
		if known := bodyNames[strings.TrimPrefix(t, "apigen.")]; known != "" {
			return known
		}
		return t
	}))
}

var goType = regexp.MustCompile(`apigen\.\w+`)

type requestKey struct{}

// WithRequest is r with itself in its context, for RequestOf.
func WithRequest(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), requestKey{}, r))
}

// QueryText is the query parameter name as it was sent, nil when it was not:
// for one whose operation tells what it refuses in its own words.
func QueryText(ctx context.Context, name string) *string {
	r, _ := ctx.Value(requestKey{}).(*http.Request)
	if r == nil || !r.URL.Query().Has(name) {
		return nil
	}
	v := r.URL.Query().Get(name)
	return &v
}

// Member is the member name of a body, read as T; nil when it is absent or
// null. docs/openapi.yml leaves such a member open where its operation refuses
// what it lacks in its own words. in is the name of the body in the message.
func Member[T any](raw json.RawMessage, in, name string) (*T, error) {
	if raw == nil || string(raw) == "null" {
		return nil, nil
	}
	var v T
	var wrong *json.UnmarshalTypeError
	if err := json.Unmarshal(raw, &v); errors.As(err, &wrong) {
		wrong.Struct, wrong.Field = in, strings.TrimSuffix(name+"."+wrong.Field, ".")
		return nil, Errorf(http.StatusBadRequest, "The request body is not valid JSON: %v", wrong)
	}
	return &v, nil
}
