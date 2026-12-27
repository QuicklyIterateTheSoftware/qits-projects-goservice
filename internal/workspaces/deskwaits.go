package workspaces

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// DeskWait is an open wait of a project's desk (qits-5515).
type DeskWait struct {
	ID string
	// Label is what the desk called it.
	Label string
	// Event is the event it waits for; "" for a timer.
	Event string
	// SubjectKind is what it waits on, such as RELEASE_REQUEST, OTHER or TIMER;
	// "" when it is not known. Subject is that one's qualified id, else its
	// id as the wait names it; "" for none.
	SubjectKind, Subject string
	// TargetStates are the states of the subject it waits for; none when it
	// names none.
	TargetStates []string
	CreatedAt    time.Time
	// ExpiresAt is when it times out; nil only for a very old one.
	ExpiresAt *time.Time
}

// DeskWaits are the open waits of the desk of the project with this slug,
// newest first.
func (c *Client) DeskWaits(ctx context.Context, project string) ([]DeskWait, error) {
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/desks/"+url.PathEscape(project)+"/waits?state=OPEN", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("qits-workspaces refused the desk's waits with %d: %s", status, clip(body))
	}
	var answer struct {
		Waits *[]struct {
			ID                 string          `json:"id"`
			Label              string          `json:"label"`
			Selection          json.RawMessage `json:"selection"`
			SubjectKind        string          `json:"subjectKind"`
			SubjectRef         string          `json:"subjectRef"`
			SubjectQualifiedID string          `json:"subjectQualifiedId"`
			TargetStates       []string        `json:"targetStates"`
			CreatedAt          time.Time       `json:"createdAt"`
			ExpiresAt          *time.Time      `json:"expiresAt"`
		} `json:"waits"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("qits-workspaces answered the desk's waits unreadably: %w", err)
	}
	if answer.Waits == nil {
		return nil, fmt.Errorf("qits-workspaces answered no list of the desk's waits: %s", clip(body))
	}
	out := make([]DeskWait, 0, len(*answer.Waits))
	for _, w := range *answer.Waits {
		if w.ID == "" {
			return nil, fmt.Errorf("qits-workspaces answered a wait of the desk without its id")
		}
		// A selection is null for a timer, and a text when it was stored as no JSON.
		var selection struct {
			Event string `json:"event"`
		}
		_ = json.Unmarshal(w.Selection, &selection)
		out = append(out, DeskWait{ID: w.ID, Label: w.Label, Event: selection.Event, SubjectKind: w.SubjectKind,
			Subject: cmp.Or(w.SubjectQualifiedID, w.SubjectRef), TargetStates: w.TargetStates, CreatedAt: w.CreatedAt, ExpiresAt: w.ExpiresAt})
	}
	return out, nil
}
