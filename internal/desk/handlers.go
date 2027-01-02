package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

const prefix = "/projects/api"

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
// platform-wide to it (Java AgentAccess.requireCallerProject, qits-3454). It is
// for doors that only read, so an agent without the project claim passes.
func (s *Service) reaches(ctx context.Context, id string) error {
	if err := s.exists(ctx, id); err != nil {
		return err
	}
	return access.RequireCallerRead(caller.From(ctx), id)
}

// unknown is a 404 refusal of the agents and front-desk APIs, which say it as
// {"reason": ...}.
type unknown string

func (u unknown) Error() string { return string(u) }

// known reads the project for the agents' doors: a missing one is unknown, then the
// desk is bound to it.
func (s *Service) known(ctx context.Context, id string) error {
	if _, err := s.q().GetProject(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return unknown("No project " + id + ".")
	} else if err != nil {
		return err
	}
	return access.RequireCallerProject(caller.From(ctx), id)
}

// refuse answers err on one of them.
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
		return a, unknown("No named agent " + name + " (known: " + agentNames() + ").")
	}
	return a, nil
}

func agentNames() string {
	names := make([]string, len(Agents))
	for i, a := range Agents {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

// The doors below name a project, which must exist and be one the caller may
// act in. The desk and the Refiner they reach are the platform's one of each
// (qits-5404).

func (s *Service) promptDesk(ctx context.Context, text string) Reply {
	if mark := guide.Mark(guide.RenderHash(ctx, s.D, "desk")); mark != "" {
		text = mark + "\n\n" + text
	}
	return s.prompt(ctx, DeskAgent.Name, text)
}

// agentRefusal is a refusal of startAgent, whose own ones say a reason.
func agentRefusal[A any](answer func(apigen.NamedAgentRefusal) A) func(apigen.Refusal) A {
	return func(r apigen.Refusal) A {
		return answer(apigen.NamedAgentRefusal{Message: r.Message, Error: r.Error, Code: r.Code})
	}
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
	a.promptDesk(r.Context(), text).write(w)
}

// GetFrontDeskLastAnswer answers GET /projects/api/projects/{projectId}/front-desk/last-answer.
func (a API) GetFrontDeskLastAnswer(w http.ResponseWriter, r *http.Request) {
	if err := a.known(r.Context(), r.PathValue("projectId")); err != nil {
		a.refuse(w, r, err)
		return
	}
	a.lastAnswer(r.Context(), DeskAgent.Name).write(w)
}

func (s *Service) listAgents(ctx context.Context, call apigen.ListAgentsCall) (none apigen.ListAgentsAnswer, _ error) {
	if err := s.reaches(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	list, err := s.ListAgents(ctx)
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
	if named != DeskAgent {
		reply, err := a.Service.PromptAgent(r.Context(), named, text)
		if err != nil {
			app.WriteError(w, r, a.D.Log, err)
			return
		}
		reply.write(w)
		return
	}
	if err := a.Ensure(r.Context()); err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	a.promptDesk(r.Context(), text).write(w)
}

func (s *Service) startAgent(ctx context.Context, call apigen.StartAgentCall) (none apigen.StartAgentAnswer, _ error) {
	a, err := agentNamed(call.Name())
	if missing := s.known(ctx, call.ProjectID()); missing != nil {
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
		err = s.Ensure(ctx)
	} else {
		err = s.StartAgent(ctx, a)
	}
	if err != nil {
		return none, err
	}
	list, err := s.ListAgents(ctx)
	if err != nil {
		return none, err
	}
	for _, v := range list {
		if v.Name == a.Name {
			return apigen.StartAgent200(v), nil
		}
	}
	return none, errors.New("the agent " + a.Name + " is not among the named agents")
}

// setNamedAgentHarness answers PUT /projects/api/projects/{projectId}/agents/{name}/harness.
// Persists the chosen harness for desk (front_desk.next_harness) or another named agent
// (named_agent.harness) so subsequent reconciles preserve it without triggering a competing
// EndSession or reconcileAndApply that would race an in-place transition in qits-workspaces (qits-6221).
func (s *Service) setNamedAgentHarness(ctx context.Context, call apigen.SetNamedAgentHarnessCall) (none apigen.SetNamedAgentHarnessAnswer, _ error) {
	if err := s.mayReplace(ctx, call.ProjectID()); err != nil {
		return none, err
	}
	named, ok := findAgent(call.Name())
	if !ok {
		return none, app.Errorf(http.StatusNotFound, "No named agent %s (known: %s).", call.Name(), agentNames())
	}
	body, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	if body.Harness.IsZero() {
		return none, app.Errorf(http.StatusBadRequest, "harness is required")
	}
	home, ok, err := s.home(ctx)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, noHome()
	}
	if named == DeskAgent {
		if _, ok, err := s.deskOf(ctx, home.ID); err != nil {
			return none, err
		} else if !ok {
			return none, noDesk()
		}
		n, err := s.q().SetFrontDeskNextHarness(ctx, store.SetFrontDeskNextHarnessParams{ProjectID: home.ID, Harness: body.Harness.String()})
		if err != nil {
			return none, err
		}
		if n > 0 {
			s.D.Log.Info("persisted desk harness", "project", home.ID, "harness", body.Harness.String(), "by", caller.From(ctx).Author())
		}
	} else {
		if err := s.ensureAgentRow(ctx, home.ID, named); err != nil {
			return none, err
		}
		n, err := s.q().SetNamedAgentHarness(ctx, store.SetNamedAgentHarnessParams{ProjectID: home.ID, Name: named.Name, Harness: body.Harness.String()})
		if err != nil {
			return none, err
		}
		if n > 0 {
			s.D.Log.Info("persisted named agent harness", "project", home.ID, "agent", named.Name, "harness", body.Harness.String(), "by", caller.From(ctx).Author())
		}
	}
	return apigen.SetNamedAgentHarness200(apigen.NamedAgentHarnessResponse{Name: named.Name, Harness: body.Harness}), nil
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
	a.lastAnswer(r.Context(), named.Name).write(w)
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

// getDeskOpening composes the message and sends nothing. For another project
// than the platform's there is none, as it has no trigger messages.
func (s *Service) getDeskOpening(ctx context.Context, call apigen.GetDeskOpeningCall) (none apigen.GetDeskOpeningAnswer, _ error) {
	id := call.ProjectID()
	if err := s.reaches(ctx, id); err != nil {
		return none, err
	}
	at := s.D.Clock()
	msg, err := s.Triggers.Opening(ctx, id)
	if err != nil {
		return none, err
	}
	return apigen.GetDeskOpening200(apigen.DeskOpening{Message: msg, ComposedAt: at.UTC().Truncate(time.Microsecond)}), nil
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
	// A line without a project is about its window's (desktriggers.projectOf).
	about := []string{projectID}
	for _, e := range lines {
		for _, of := range []*string{e.ProjectID, e.ShownProjectID} {
			if of != nil {
				about = append(about, *of)
			}
		}
	}
	projects, err := q.ProjectSlugs(ctx, about)
	if err != nil {
		return nil, err
	}
	slugs := map[string]string{}
	for _, p := range projects {
		slugs[p.ID] = p.Slug
	}
	byWindow := map[string][]triggerEvent{}
	for _, e := range lines {
		of := projectID
		if e.ProjectID != nil {
			of = *e.ProjectID
		}
		ref, label, cause := e.ItemRef, e.Label, e.Cause
		if e.Source == desktriggers.SourceWait {
			// What is stored is the wait's id and the whole turn (qits-5450).
			shown := desktriggers.ShownWait(e)
			ref, label, cause = shown.Ref, &shown.Label, nil
			of = cmp.Or(shown.ProjectID, projectID)
		}
		byWindow[e.WindowID] = append(byWindow[e.WindowID], triggerEvent{Source: e.Source, ItemRef: ref, ProjectSlug: slugs[of],
			Label: label, Cause: cause, CommentID: e.CommentID, EventID: e.EventID, OccurredAt: events.Raw(e.OccurredAt),
			DroppedAt: events.RawPtr(e.DroppedAt), DroppedReason: e.DroppedReason})
	}
	out := make([]triggerMessage, 0, len(windows))
	for _, win := range windows {
		evs := byWindow[win.ID]
		if evs == nil {
			evs = []triggerEvent{}
		}
		out = append(out, triggerMessage{ID: win.ID, State: win.State, OpenedAt: events.Raw(win.OpenedAt),
			ClosedAt: events.RawPtr(win.ClosedAt), AcceptedAt: events.RawPtr(win.AcceptedAt),
			Attempts: win.Attempts, LastStatus: win.LastStatus, LastDetail: win.LastDetail, CommandID: win.CommandID,
			QueuePosition: win.QueuePosition, SentAt: events.RawPtr(win.SentAt), NudgedAt: events.RawPtr(win.NudgedAt),
			ConfirmedAt: events.RawPtr(win.ConfirmedAt), Issue: win.Issue, Message: win.Message, Events: evs})
	}
	return out, nil
}
