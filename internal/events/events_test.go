package events_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
)

type bus struct {
	got []eventstream.Event
	err error
}

func (b *bus) Publish(_ context.Context, e eventstream.Event) (string, error) {
	b.got = append(b.got, e)
	return "", b.err
}

func TestPublishPrefixesTheName(t *testing.T) {
	b := &bus{}
	p := &events.Publisher{Bus: b, Prefix: "shadow."}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p.Publish(context.Background(), events.NameProjectCreated, at, events.ProjectCreated{})
	p.Publish(context.Background(), events.NameProjectDeleted, time.Time{}, nil)
	if len(b.got) != 2 || b.got[0].Name != "shadow.ProjectCreated" || !b.got[0].OccurredAt.Equal(at) || b.got[1].OccurredAt.IsZero() {
		t.Fatalf("%+v", b.got)
	}
}

func TestPublishNeverFails(t *testing.T) {
	var nilP *events.Publisher
	nilP.Publish(context.Background(), "X", time.Now(), nil)
	(&events.Publisher{}).Publish(context.Background(), "X", time.Now(), nil)
	var buf bytes.Buffer
	p := &events.Publisher{Bus: &bus{err: errors.New("down")}, Log: slog.New(slog.NewTextHandler(&buf, nil))}
	p.Publish(context.Background(), "X", time.Now(), nil)
	if !bytes.Contains(buf.Bytes(), []byte("neither delivered nor stored")) {
		t.Fatalf("log: %s", buf.String())
	}
	(&events.Publisher{Bus: &bus{err: errors.New("down")}}).Publish(context.Background(), "X", time.Now(), nil)
}

func TestInstant(t *testing.T) {
	base := time.Date(2026, 7, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	for _, c := range []struct {
		ns   int
		want string
	}{
		{0, "2026-07-01T11:00:00Z"},
		{120_000_000, "2026-07-01T11:00:00.120Z"},
		{120_500_000, "2026-07-01T11:00:00.120500Z"},
		{120_500_001, "2026-07-01T11:00:00.120500001Z"},
	} {
		if got := events.Instant(base.Add(time.Duration(c.ns))); got != c.want {
			t.Errorf("%d: %s", c.ns, got)
		}
	}
	if events.InstantPtr(nil) != nil || *events.InstantPtr(&base) != "2026-07-01T11:00:00Z" {
		t.Fatal("ptr")
	}
}
