package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

const prefix = "/projects/api"

func itoa(n int) string { return strconv.Itoa(n) }

// writeMessage answers a refusal of the agents and front-desk APIs:
// {"reason": ...} (Java Refusal).
func writeMessage(w http.ResponseWriter, status int, reason string) {
	app.JSON(w, status, apigen.NamedAgentRefusal{Reason: reason})
}

// promptText reads a prompt's text; "" for none. A body over the cap is
// refused.
func (s *Service) promptText(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, err := app.ReadBody(r)
	if err != nil {
		app.WriteError(w, r, s.D.Log, err)
		return "", false
	}
	var body apigen.NamedAgentPromptRequest
	_ = json.Unmarshal(raw, &body)
	return body.Text, true
}

// reaches reads the project (404 first), then binds every caller that is not
// platform-wide to it (Java AgentAccess.requireCallerProject, qits-3454).
func (s *Service) reaches(ctx context.Context, id string) error {
	if err := s.exists(ctx, id); err != nil {
		return err
	}
	return access.RequireCallerProject(caller.From(ctx), id)
}

// bound is reaches for the agent-container doors (Java
// AgentContainerController.requireDeskProject): a platform-wide caller is not
// even read the project, so an unknown id answers ABSENT to it.
func (s *Service) bound(ctx context.Context, id string) error {
	if caller.From(ctx).IsPlatformWide() {
		return nil
	}
	return s.reaches(ctx, id)
}

// unknown is a 404 refusal of the agents and front-desk APIs, which say it as
// {"reason": ...}.
type unknown string

func (u unknown) Error() string { return string(u) }

// known reads the project for the relays: a missing one is unknown, then the
// desk is bound to it.
func (s *Service) known(ctx context.Context, id string) error {
	if _, err := s.q().GetProject(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return unknown("No project " + id + ".")
	} else if err != nil {
		return err
	}
	return access.RequireCallerProject(caller.From(ctx), id)
}

// refuse answers err on a relay.
func (s *Service) refuse(w http.ResponseWriter, r *http.Request, err error) {
	var u unknown
	if errors.As(err, &u) {
		writeMessage(w, http.StatusNotFound, string(u))
		return
	}
	app.WriteError(w, r, s.D.Log, err)
}

// agentNamed is the named agent, or unknown.
func agentNamed(name string) (Agent, error) {
	a, ok := findAgent(name)
	if !ok {
		names := make([]string, len(Agents))
		for i, a := range Agents {
			names[i] = a.Name
		}
		return a, unknown("No named agent " + name + " (known: " + strings.Join(names, ", ") + ").")
	}
	return a, nil
}

func (s *Service) promptDesk(ctx context.Context, projectID, text string) Reply {
	return s.PromptDesk(ctx, projectID, guide.Pointer(guide.RenderHash(ctx, s.D, "desk"))+"\n\n"+text)
}

// agentRefusal is a refusal of startAgent, whose own ones say a reason.
func agentRefusal[A any](answer func(apigen.NamedAgentRefusal) A) func(apigen.Refusal) A {
	return func(r apigen.Refusal) A {
		return answer(apigen.NamedAgentRefusal{Message: r.Message, Error: r.Error, Code: r.Code})
	}
}

func (s *Service) ensureFrontDesk(ctx context.Context, call apigen.EnsureFrontDeskCall) (none apigen.EnsureFrontDeskAnswer, _ error) {
	if err := s.bound(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	st, err := s.Ensure(ctx, call.ProjectID())
	if err != nil {
		return none, err
	}
	return apigen.EnsureFrontDesk200(apigen.AgentContainerResponse{Container: st}), nil
}

func (s *Service) stopFrontDesk(ctx context.Context, call apigen.StopFrontDeskCall) (none apigen.StopFrontDeskAnswer, _ error) {
	if err := s.bound(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	st, err := s.Stop(ctx, call.ProjectID())
	if err != nil {
		return none, err
	}
	return apigen.StopFrontDesk200(apigen.AgentContainerResponse{Container: st}), nil
}

func (s *Service) getFrontDesk(ctx context.Context, call apigen.GetFrontDeskCall) (none apigen.GetFrontDeskAnswer, _ error) {
	if err := s.bound(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	st, err := s.Get(ctx, call.ProjectID())
	if err != nil {
		return none, err
	}
	return apigen.GetFrontDesk200(apigen.AgentContainerResponse{Container: st}), nil
}

func (s *Service) deleteFrontDesk(ctx context.Context, call apigen.DeleteFrontDeskCall) (none apigen.DeleteFrontDeskAnswer, _ error) {
	if err := s.bound(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	if err := s.Remove(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	return apigen.DeleteFrontDesk204(), nil
}

// PromptFrontDesk answers POST /projects/api/projects/{projectId}/front-desk/prompt.
func (a API) PromptFrontDesk(w http.ResponseWriter, r *http.Request) {
	text, ok := a.promptText(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(text) == "" {
		writeMessage(w, http.StatusBadRequest, "A prompt needs text.")
		return
	}
	if err := a.known(r.Context(), r.PathValue("projectId")); err != nil {
		a.refuse(w, r, err)
		return
	}
	a.promptDesk(r.Context(), r.PathValue("projectId"), text).write(w)
}

// GetFrontDeskLastAnswer answers GET /projects/api/projects/{projectId}/front-desk/last-answer.
func (a API) GetFrontDeskLastAnswer(w http.ResponseWriter, r *http.Request) {
	if err := a.known(r.Context(), r.PathValue("projectId")); err != nil {
		a.refuse(w, r, err)
		return
	}
	a.deskAnswer(r.Context(), r.PathValue("projectId")).write(w)
}

func (s *Service) listAgents(ctx context.Context, call apigen.ListAgentsCall) (none apigen.ListAgentsAnswer, _ error) {
	id := call.ProjectID()
	if err := s.reaches(ctx, id); err != nil {
		return none, err
	}
	list, err := s.ListAgents(ctx, id)
	if err != nil {
		return none, err
	}
	return apigen.ListAgents200(apigen.NamedAgents{Agents: list}), nil
}

// PromptAgent answers POST /projects/api/projects/{projectId}/agents/{name}/prompt.
func (a API) PromptAgent(w http.ResponseWriter, r *http.Request) {
	text, ok := a.promptText(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(text) == "" {
		writeMessage(w, http.StatusBadRequest, "A prompt needs text.")
		return
	}
	if err := a.known(r.Context(), r.PathValue("projectId")); err != nil {
		a.refuse(w, r, err)
		return
	}
	named, err := agentNamed(r.PathValue("name"))
	if err != nil {
		a.refuse(w, r, err)
		return
	}
	id := r.PathValue("projectId")
	if named != DeskAgent {
		reply, err := a.Service.PromptAgent(r.Context(), id, named, text)
		if err != nil {
			app.WriteError(w, r, a.D.Log, err)
			return
		}
		reply.write(w)
		return
	}
	if _, err := a.Ensure(r.Context(), id); err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	a.promptDesk(r.Context(), id, text).write(w)
}

func (s *Service) startAgent(ctx context.Context, call apigen.StartAgentCall) (none apigen.StartAgentAnswer, _ error) {
	id := call.ProjectID()
	a, err := agentNamed(call.Name())
	if missing := s.known(ctx, id); missing != nil {
		err = missing
	}
	var u unknown
	if errors.As(err, &u) {
		return apigen.StartAgent404(apigen.NamedAgentRefusal{Reason: string(u)}), nil
	}
	if err != nil {
		return none, err
	}
	if a == DeskAgent {
		_, err = s.Ensure(ctx, id)
	} else {
		err = s.StartAgent(ctx, id, a)
	}
	if err != nil {
		return none, err
	}
	list, err := s.ListAgents(ctx, id)
	if err != nil {
		return none, err
	}
	for _, v := range list {
		if v.Name == a.Name {
			return apigen.StartAgent200(v), nil
		}
	}
	return none, errors.New("the agent " + a.Name + " is not among the project's agents")
}

// GetAgentLastAnswer answers GET /projects/api/projects/{projectId}/agents/{name}/last-answer.
func (a API) GetAgentLastAnswer(w http.ResponseWriter, r *http.Request) {
	if err := a.known(r.Context(), r.PathValue("projectId")); err != nil {
		a.refuse(w, r, err)
		return
	}
	named, err := agentNamed(r.PathValue("name"))
	if err != nil {
		a.refuse(w, r, err)
		return
	}
	id := r.PathValue("projectId")
	if named != DeskAgent {
		a.AgentLastAnswer(r.Context(), id, named).write(w)
		return
	}
	a.deskAnswer(r.Context(), id).write(w)
}

func (s *Service) listDeskTriggerMessages(ctx context.Context, call apigen.ListDeskTriggerMessagesCall) (none apigen.ListDeskTriggerMessagesAnswer, _ error) {
	limit := 20
	if raw := app.QueryText(ctx, "limit"); raw != nil {
		n, err := strconv.Atoi(*raw)
		if err != nil || n < 1 || n > 100 {
			return none, app.Errorf(http.StatusBadRequest, "limit must be between 1 and 100, was %s", *raw)
		}
		limit = n
	}
	id := call.ProjectID()
	if err := s.reaches(ctx, id); err != nil {
		return none, err
	}
	list, err := s.triggerMessages(ctx, id, limit)
	if err != nil {
		return none, err
	}
	return apigen.ListDeskTriggerMessages200(apigen.DeskTriggerMessages{Messages: list}), nil
}

func (s *Service) listLaunchPins(ctx context.Context, call apigen.ListLaunchPinsCall) (none apigen.ListLaunchPinsAnswer, _ error) {
	return apigen.ListLaunchPins200(apigen.LaunchPins{GeneratedAt: events.Raw(s.D.Clock()), Pins: pins(s.D.Config.Desk)}), nil
}

// exists is nil for a project that exists, its 404 otherwise.
func (s *Service) exists(ctx context.Context, id string) error {
	_, err := s.q().GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return projects.NotFound(id)
	}
	return err
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	pin            = apigen.LaunchPin
	triggerMessage = apigen.DeskTriggerMessage
	triggerEvent   = apigen.DeskTriggerEvent
)

// pins are the launch pins, by image then by what they launch.
func pins(cfg config.Desk) []pin {
	out := []pin{}
	for _, p := range []struct{ repo, version, launches string }{
		{cfg.AgentImageRepo, cfg.AgentImageVersion, "agent"},
		{cfg.RefinementImageRepo, cfg.RefinementImageVersion, "refinement"},
	} {
		repo, version := strings.TrimSpace(p.repo), strings.TrimSpace(p.version)
		if repo == "" || version == "" {
			continue
		}
		out = append(out, pin{Image: registryRelative(repo), Version: version, Launches: p.launches})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Image != out[j].Image {
			return out[i].Image < out[j].Image
		}
		return out[i].Launches < out[j].Launches
	})
	return out
}

// registryRelative drops a first segment that names a registry.
func registryRelative(repo string) string {
	first, rest, ok := strings.Cut(repo, "/")
	if ok && strings.ContainsAny(first, ".:") {
		return rest
	}
	return repo
}

// triggerMessages are the project's newest windows with their lines.
func (s *Service) triggerMessages(ctx context.Context, projectID string, limit int) ([]triggerMessage, error) {
	q := s.q()
	windows, err := q.ListDeskTriggerWindows(ctx, store.ListDeskTriggerWindowsParams{ProjectID: projectID, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(windows))
	for i, win := range windows {
		ids[i] = win.ID
	}
	lines, err := q.ListDeskTriggerEvents(ctx, ids)
	if err != nil {
		return nil, err
	}
	byWindow := map[string][]triggerEvent{}
	for _, e := range lines {
		byWindow[e.WindowID] = append(byWindow[e.WindowID], triggerEvent{Source: e.Source, ItemRef: e.ItemRef, ItemID: e.ItemID,
			Label: e.Label, Cause: e.Cause, CommentID: e.CommentID, EventID: e.EventID, OccurredAt: events.Raw(e.OccurredAt),
			DroppedAt: events.RawPtr(e.DroppedAt), DroppedReason: e.DroppedReason})
	}
	out := make([]triggerMessage, 0, len(windows))
	for _, win := range windows {
		evs := byWindow[win.ID]
		if evs == nil {
			evs = []triggerEvent{}
		}
		out = append(out, triggerMessage{ID: win.ID, State: win.State, OpenedAt: events.Raw(win.OpenedAt),
			ClosesAt: events.Raw(win.ClosesAt), ClosedAt: events.RawPtr(win.ClosedAt), AcceptedAt: events.RawPtr(win.AcceptedAt),
			Attempts: win.Attempts, LastStatus: win.LastStatus, LastDetail: win.LastDetail, CommandID: win.CommandID,
			QueuePosition: win.QueuePosition, SentAt: events.RawPtr(win.SentAt), NudgedAt: events.RawPtr(win.NudgedAt),
			ConfirmedAt: events.RawPtr(win.ConfirmedAt), Issue: win.Issue, Message: win.Message, Events: evs})
	}
	return out, nil
}
