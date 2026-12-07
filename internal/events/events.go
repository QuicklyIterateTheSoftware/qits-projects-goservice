// Package events is the one place this service publishes events. Every name
// goes out with the configured prefix (QITS_EVENTSTREAM_NAME_PREFIX, default
// "shadow."), so while the Java service runs no listener of the Java flow
// takes this service's events for its own. The cutover (qits-3397) sets the
// prefix empty.
//
// The names and payloads are the Java service's: its records, serialised as
// the Java bus does (keys sorted, nulls left out, which the eventstream
// library does for us), and the instants written as Java's Instant.toString.
package events

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
)

// Bus publishes an event. *eventstream.Bus is one.
type Bus interface {
	Publish(ctx context.Context, e eventstream.Event) (string, error)
}

// Publisher sends this service's events.
type Publisher struct {
	Bus Bus
	// Prefix goes before every name; "" is none.
	Prefix string
	Log    *slog.Logger
}

// Publish sends one event, best effort: the work it reports has already been
// stored, so a failure is logged and never fails the caller, as in Java.
func (p *Publisher) Publish(ctx context.Context, name string, at time.Time, payload any) {
	if p == nil || p.Bus == nil {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	name = p.Prefix + name
	if _, err := p.Bus.Publish(ctx, eventstream.Event{Name: name, OccurredAt: at, Payload: payload}); err != nil {
		p.log().Error("an event was neither delivered nor stored", "event", name, "error", err)
	}
}

func (p *Publisher) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// Instant writes t as Java's Instant.toString does: UTC, and the fraction in
// groups of three digits, none when it is zero.
func Instant(t time.Time) string {
	t = t.UTC()
	base := t.Format("2006-01-02T15:04:05")
	ns := t.Nanosecond()
	switch {
	case ns == 0:
		return base + "Z"
	case ns%1_000_000 == 0:
		return fmt.Sprintf("%s.%03dZ", base, ns/1_000_000)
	case ns%1_000 == 0:
		return fmt.Sprintf("%s.%06dZ", base, ns/1_000)
	}
	return fmt.Sprintf("%s.%09dZ", base, ns)
}

// InstantPtr is Instant of t, nil for nil.
func InstantPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := Instant(*t)
	return &s
}

// The project events (Java bus/ProjectCreated, ProjectChanged, ProjectDeleted).
const (
	NameProjectCreated = "ProjectCreated"
	NameProjectChanged = "ProjectChanged"
	NameProjectDeleted = "ProjectDeleted"
)

// ProjectCreated: a project exists.
type ProjectCreated struct {
	ProjectID            string `json:"projectId"`
	Slug                 string `json:"slug"`
	ProjectName          string `json:"projectName"`
	SupportsEnvironments bool   `json:"supportsEnvironments"`
	CreatedAt            string `json:"createdAt"`
}

// ProjectChanged: a project's announced configuration, restated.
type ProjectChanged struct {
	ProjectID            string `json:"projectId"`
	Slug                 string `json:"slug"`
	ProjectName          string `json:"projectName"`
	SupportsEnvironments bool   `json:"supportsEnvironments"`
	FrontDeskLifecycle   string `json:"frontDeskLifecycle"`
	ChangedAt            string `json:"changedAt"`
}

// ProjectDeleted: a project is gone.
type ProjectDeleted struct {
	ProjectID string `json:"projectId"`
	Slug      string `json:"slug"`
	DeletedAt string `json:"deletedAt"`
}
