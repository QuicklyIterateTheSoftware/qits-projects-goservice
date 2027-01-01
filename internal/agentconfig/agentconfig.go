// Package agentconfig is agent configuration (qits-3394, qits-6154): the
// code-defined agent session surfaces (from agentdefaults, with dynamic
// queue-aware rendering), the external MCP catalog and its write-only
// credentials, the harness capabilities containers report, and the document a
// container is created with.
//
// Secrets: a credential's value is read in one place, the document
// (Document), and goes nowhere else: no other answer, no log line, no error
// message carries it.
package agentconfig

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// Service is agent configuration.
type Service struct {
	D *app.Deps
	// externalKeys overrides agentdefaults.ExternalMcpKeys in tests.
	externalKeys func(surface string) []string
}

func (s Service) externalMcpKeys(surface string) []string {
	if s.externalKeys != nil {
		return s.externalKeys(surface)
	}
	return agentdefaults.ExternalMcpKeys(surface)
}

func (s Service) q() *store.Queries { return store.New(s.D.DB) }

// inTx runs fn in one transaction.
func (s Service) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.D.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(s.q().WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s Service) log() *slog.Logger {
	if s.D.Log != nil {
		return s.D.Log
	}
	return slog.Default()
}

func badRequest(msg string) error { return &app.HTTPError{Status: http.StatusBadRequest, Message: msg} }

func notFound(msg string) error { return &app.HTTPError{Status: http.StatusNotFound, Message: msg} }

// changedBy is the caller's name, nil for none (Java
// EntitiesPrincipal.changedBy).
func changedBy(c caller.Caller) *string {
	if n := c.Name(); n != "" {
		return &n
	}
	return nil
}

// parseEnum is v trimmed when it is one of known, as Java's Enum.valueOf.
func parseEnum(v *string, known []string) (string, bool) {
	if wording.Blank(v) {
		return "", false
	}
	t := wording.Trim(*v)
	return t, slices.Contains(known, t)
}

// encodeLines is a list as a column holds it: one per line, no newline at
// the end (Java AgentSurfaceMcpAttachment.encodeTools).
func encodeLines(values []string) string { return strings.Join(values, "\n") }

// decodeLines is the list a column holds: none for a blank column, and no
// empty values at the end, as Java's String.split drops them.
func decodeLines(encoded string) []string {
	if strings.TrimSpace(encoded) == "" {
		return []string{}
	}
	out := strings.Split(encoded, "\n")
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// orNull is s, or "null" for nil: how Java writes a null into a message.
func orNull(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}
