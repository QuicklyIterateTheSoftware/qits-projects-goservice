package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

// The daemon's routes the desk trigger sweep calls (qits-2839).
const (
	deskTurn   = "front-desk/turn"
	deskSubmit = "front-desk/submit"
)

// Prompter is the desk trigger sweep's way into a project's desk (Java
// FrontDeskPrompter.prompt, turn and submit). No method fails.
type Prompter struct{ S *Service }

var _ desktriggers.Prompter = Prompter{}

// Prompt hands the desk text and says what became of it. A call that got no
// answer says only that: the transport's error is not passed on.
func (p Prompter) Prompt(ctx context.Context, projectID, text string) desktriggers.Outcome {
	if p.S.runs(ctx, projectID) {
		return p.runnerPrompt(ctx, projectID, text)
	}
	a, err := p.S.Host.Post(ctx, projectID, deskPrompt, textBody(text))
	var cut *daemon.Unread
	if errors.As(err, &cut) && cut.Done() {
		return desktriggers.Outcome{Kind: desktriggers.PromptUnread, Status: int32(cut.Status), Detail: "The project's front desk answered " +
			itoa(cut.Status) + ", but its answer could not be read; its transcript is asked before this is typed again."}
	}
	if err != nil {
		return desktriggers.Outcome{Kind: desktriggers.PromptUnreachable, Detail: p.S.unreachable(ctx, projectID, err).Message}
	}
	r := classify(deskPrompt, false, a)
	if r.Verbatim == nil {
		return desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: int32(r.Status), Detail: r.Message}
	}
	var body struct {
		CommandID *string `json:"commandId"`
		Delivered bool    `json:"delivered"`
		Queued    bool    `json:"queued"`
		Position  *int32  `json:"position"`
	}
	parsed := json.Unmarshal(r.Verbatim, &body) == nil
	switch {
	case r.Status == http.StatusBadRequest:
		return desktriggers.Outcome{Kind: desktriggers.PromptInvalid, Status: 400, Detail: reasonOf(r.Verbatim)}
	case r.Status != http.StatusOK:
		return desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: int32(r.Status), Detail: reasonOf(r.Verbatim)}
	case parsed && body.Delivered:
		return desktriggers.Outcome{Kind: desktriggers.PromptDelivered, CommandID: body.CommandID}
	case parsed && body.Queued:
		return desktriggers.Outcome{Kind: desktriggers.PromptQueued, CommandID: body.CommandID, Position: body.Position}
	}
	return desktriggers.Outcome{Kind: desktriggers.PromptRefused, Status: http.StatusServiceUnavailable,
		Detail: "The project's front desk answered 200 but neither delivered nor queued the prompt."}
}

// Rest is the desk's state as ListAgents reads it, wherever the desk runs.
func (p Prompter) Rest(ctx context.Context, projectID string) desktriggers.Rest {
	if p.S.runs(ctx, projectID) {
		return p.runnerRest(ctx, projectID)
	}
	row, ok, err := p.S.deskOf(ctx, projectID)
	if err != nil {
		return desktriggers.Rest{}
	}
	_, live := p.S.Host.Registry.Lookup(projectID)
	v := p.S.deskState(ctx, projectID, row, ok, live)
	if v.State != apigen.NamedAgentStateIdle {
		return desktriggers.Rest{}
	}
	return desktriggers.Rest{Idle: true, Since: p.S.Host.Registry.ActivityAt(projectID, text(v.SessionID), text(v.CommandID))}
}

// Turn asks whether a turn carrying marker reached commandID's transcript,
// the kept command's when commandID is nil.
func (p Prompter) Turn(ctx context.Context, projectID, marker string, commandID *string) desktriggers.Reading {
	if p.S.runs(ctx, projectID) {
		return p.runnerTurn(ctx, projectID)
	}
	req := map[string]string{"marker": marker}
	if commandID != nil {
		req["commandId"] = *commandID
	}
	raw, _ := json.Marshal(req)
	a, err := p.S.Host.Post(ctx, projectID, deskTurn, raw)
	if err != nil {
		return desktriggers.Reading{Kind: desktriggers.TurnUnknown, Detail: p.S.unreachable(ctx, projectID, err).Message}
	}
	if a.Status == http.StatusNotFound && !hasReason(a.Body) {
		return desktriggers.Reading{Kind: desktriggers.TurnTooOld}
	}
	var node map[string]any
	if json.Unmarshal(a.Body, &node) != nil || node == nil {
		return desktriggers.Reading{Kind: desktriggers.TurnUnknown,
			Detail: "The project's front desk answered " + itoa(a.Status) + " to " + deskTurn + "."}
	}
	if a.Status == http.StatusNotFound {
		// No command named and none kept: nothing is in any transcript.
		return desktriggers.Reading{Kind: desktriggers.TurnAnswered}
	}
	if a.Status != http.StatusOK {
		return desktriggers.Reading{Kind: desktriggers.TurnUnknown,
			Detail: "The project's front desk answered " + itoa(a.Status) + " to " + deskTurn + "."}
	}
	queued, _ := node["queued"].(bool)
	kept, _ := node["keptCommandId"].(string)
	return desktriggers.Reading{Kind: desktriggers.TurnAnswered, TakenAt: instant(node["takenAt"]), Queued: queued,
		LastPromptAt: instant(node["lastPromptAt"]), IdleSince: instant(node["idleSince"]), KeptCommandID: kept}
}

// Submit sends the desk one lone Enter; "" when it was written, else why
// not.
func (p Prompter) Submit(ctx context.Context, projectID string) string {
	if p.S.runs(ctx, projectID) {
		return "qits-workspaces runs the desk and types its messages itself."
	}
	a, err := p.S.Host.Post(ctx, projectID, deskSubmit, []byte("{}"))
	if err != nil {
		return p.S.unreachable(ctx, projectID, err).Message
	}
	var node map[string]any
	parsed := json.Unmarshal(a.Body, &node) == nil && node != nil
	if submitted, _ := node["submitted"].(bool); a.Status == http.StatusOK && submitted {
		return ""
	}
	if a.Status == http.StatusNotFound && !hasReason(a.Body) {
		return "The project's front desk runs a daemon too old to serve " + deskSubmit + "."
	}
	out := "The project's front desk answered " + itoa(a.Status) + " to " + deskSubmit
	if parsed {
		out += ": " + reasonOf(a.Body)
	}
	return out
}

// reasonOf is the daemon's reason, else its message, else the body as it
// came.
func reasonOf(body []byte) string {
	var node map[string]any
	if json.Unmarshal(body, &node) == nil {
		for _, k := range []string{"reason", "message"} {
			if v, ok := node[k]; ok && v != nil {
				if s, ok := v.(string); ok {
					return s
				}
				raw, _ := json.Marshal(v)
				return string(raw)
			}
		}
	}
	return string(body)
}

func hasReason(body []byte) bool {
	var node map[string]any
	return strings.TrimSpace(string(body)) != "" && json.Unmarshal(body, &node) == nil && node["reason"] != nil
}

func instant(v any) *time.Time {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	return &t
}
