package assignees

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// Whose name a reader sees (qits-5035). A bearer names a person by the
// subject alone, so a principal can be an id, which says nothing to a reader.

const (
	// NameKeep is how long a user's name is used without asking again.
	NameKeep = 5 * time.Minute
	// NameWait is the longest a write waits for a user's name.
	NameWait = 300 * time.Millisecond
	// NameRetry is how long nobody is asked for a name after no answer.
	NameRetry = 10 * time.Second
)

var idShape = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// HoldsID is true for a text with a UUID in it: a user's subject, or the
// token of a dispatched agent.
func HoldsID(text string) bool { return idShape.MatchString(text) }

// asking is one running question for the users' names.
type asking struct {
	done  chan struct{}
	until time.Time
}

// UserName is the username of the user whose subject or username principal
// is; "" for nobody, and when qits-idp does not say in NameWait. A late
// answer serves the next call.
func (d *Directory) UserName(ctx context.Context, principal string) string {
	if d == nil || d.Users == nil || principal == "" {
		return ""
	}
	d.mu.Lock()
	name, now := usernameOf(d.users.rows, principal), d.now()
	keep := NameKeep
	if name == "" && HoldsID(principal) {
		keep = TTL // perhaps a new user
	}
	if !d.users.at.IsZero() && now.Sub(d.users.at) < keep {
		d.mu.Unlock()
		return name
	}
	ask := d.asked
	if ask == nil {
		if !d.unanswered.IsZero() && now.Sub(d.unanswered) < NameRetry {
			d.mu.Unlock()
			return name
		}
		ask = &asking{make(chan struct{}), time.Now().Add(NameWait)}
		d.asked = ask
		go d.askNames(context.WithoutCancel(ctx), ask)
	}
	d.mu.Unlock()
	late := time.NewTimer(time.Until(ask.until))
	defer late.Stop()
	select {
	case <-ask.done:
	case <-late.C:
	case <-ctx.Done():
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return usernameOf(d.users.rows, principal)
}

func (d *Directory) askNames(ctx context.Context, ask *asking) {
	_, err := d.persons(ctx, true)
	d.mu.Lock()
	d.asked, d.unanswered = nil, time.Time{}
	if err != nil {
		d.unanswered = d.now()
	}
	d.mu.Unlock()
	close(ask.done)
}

func usernameOf(users []Person, principal string) string {
	for _, p := range users {
		if p.Username != "" && (strings.EqualFold(p.Subject, principal) || p.Username == principal) {
			return p.Username
		}
	}
	return ""
}
