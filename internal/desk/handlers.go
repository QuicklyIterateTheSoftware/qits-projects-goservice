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
	app.JSON(w, status, struct {
		Reason string `json:"reason"`
	}{reason})
}

// Handlers are the desk's APIs and the daemon's raw routes, keyed as the
// route tables name them. None without a desk attached.
func Handlers(d *app.Deps) map[string]http.Handler {
	s, ok := d.Desk.(*Service)
	if !ok {
		return map[string]http.Handler{}
	}
	out := s.Host.Handlers()
	for k, h := range s.handlers() {
		out[k] = h
	}
	return out
}

// pointer is the brief pointer before a prompt to the desk (Java
// DeskBrief.pointer).
func pointer(hash string) string {
	if hash == "" {
		return "Run `qits help guide` and follow your brief. `qits help guide --hash-only` prints its current hash:" +
			" re-read the guide only when that differs from the hash you last read."
	}
	return "Run `qits help guide` and follow your brief. Its guide-hash is " + hash + ": re-read the guide only when that" +
		" differs from the hash you last read."
}

// promptText reads a prompt's text; "" for none. A body over the cap is
// refused.
func promptText(w http.ResponseWriter, r *http.Request, log func(http.ResponseWriter, error)) (string, bool) {
	raw, err := app.ReadBody(r)
	if err != nil {
		log(w, err)
		return "", false
	}
	var body struct {
		Text *string `json:"text"`
	}
	_ = json.Unmarshal(raw, &body)
	if body.Text == nil {
		return "", true
	}
	return *body.Text, true
}

func (s *Service) handlers() map[string]http.Handler {
	fail := func(w http.ResponseWriter, err error) { app.WriteError(w, s.D.Log, err) }
	container := func(w http.ResponseWriter, st State, err error) {
		if err != nil {
			fail(w, err)
			return
		}
		app.JSON(w, http.StatusOK, map[string]State{"container": st})
	}
	// desk reads the project (404 first), then binds the delivery desk to
	// it (Java AgentAccess.requireDeskProject).
	desk := func(r *http.Request) error {
		id := r.PathValue("projectId")
		if err := s.exists(r.Context(), id); err != nil {
			return err
		}
		return access.RequireDeskProject(caller.From(r.Context()), id)
	}
	// bound binds the delivery desk to the project before the project is
	// read, as AgentContainerController does (a desk naming another
	// project's unknown id is a 403, not a 404).
	bound := func(r *http.Request) error {
		return access.RequireDeskProject(caller.From(r.Context()), r.PathValue("projectId"))
	}
	// known reads the project for the relays: an unknown one is a 404
	// refusal, then the desk is bound to it.
	known := func(w http.ResponseWriter, r *http.Request) bool {
		id := r.PathValue("projectId")
		if _, err := s.q().GetProject(r.Context(), id); errors.Is(err, pgx.ErrNoRows) {
			writeMessage(w, http.StatusNotFound, "No project "+id+".")
			return false
		} else if err != nil {
			fail(w, err)
			return false
		}
		if err := access.RequireDeskProject(caller.From(r.Context()), id); err != nil {
			fail(w, err)
			return false
		}
		return true
	}
	agent := func(w http.ResponseWriter, name string) (Agent, bool) {
		a, ok := findAgent(name)
		if !ok {
			names := make([]string, len(Agents))
			for i, a := range Agents {
				names[i] = a.Name
			}
			writeMessage(w, http.StatusNotFound, "No named agent "+name+" (known: "+strings.Join(names, ", ")+").")
		}
		return a, ok
	}
	promptDesk := func(ctx context.Context, projectID, text string) Reply {
		body := textBody(pointer(guide.RenderHash(ctx, s.D, "desk")) + "\n\n" + text)
		return s.relay(ctx, projectID, http.MethodPost, deskPrompt, body, false)
	}
	base := prefix + "/projects/{projectId}"
	return map[string]http.Handler{
		"POST " + base + "/agent-container/ensure": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := bound(r); err != nil {
				fail(w, err)
				return
			}
			st, err := s.Ensure(r.Context(), r.PathValue("projectId"))
			container(w, st, err)
		}),
		"POST " + base + "/agent-container/stop": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := bound(r); err != nil {
				fail(w, err)
				return
			}
			st, err := s.Stop(r.Context(), r.PathValue("projectId"))
			container(w, st, err)
		}),
		// Java gap, mirrored: the read binds neither the desk nor an agent
		// to the project (AgentContainerController.java:143, get, calls no
		// requireDeskProject).
		"GET " + base + "/agent-container": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			st, err := s.Get(r.Context(), r.PathValue("projectId"))
			container(w, st, err)
		}),
		"DELETE " + base + "/agent-container": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := bound(r); err != nil {
				fail(w, err)
				return
			}
			if err := s.Remove(r.Context(), r.PathValue("projectId")); err != nil {
				fail(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}),
		"POST " + base + "/front-desk/prompt": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			text, ok := promptText(w, r, fail)
			if !ok {
				return
			}
			if strings.TrimSpace(text) == "" {
				writeMessage(w, http.StatusBadRequest, "A prompt needs text.")
				return
			}
			if !known(w, r) {
				return
			}
			promptDesk(r.Context(), r.PathValue("projectId"), text).write(w)
		}),
		"GET " + base + "/front-desk/last-answer": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !known(w, r) {
				return
			}
			s.relay(r.Context(), r.PathValue("projectId"), http.MethodGet, deskLastAnswer, nil, true).write(w)
		}),
		"GET " + base + "/agents": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("projectId")
			if err := desk(r); err != nil {
				fail(w, err)
				return
			}
			list, err := s.ListAgents(r.Context(), id)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string][]AgentView{"agents": list})
		}),
		"POST " + base + "/agents/{name}/prompt": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			text, ok := promptText(w, r, fail)
			if !ok {
				return
			}
			if strings.TrimSpace(text) == "" {
				writeMessage(w, http.StatusBadRequest, "A prompt needs text.")
				return
			}
			if !known(w, r) {
				return
			}
			a, ok := agent(w, r.PathValue("name"))
			if !ok {
				return
			}
			id := r.PathValue("projectId")
			if a != DeskAgent {
				reply, err := s.PromptAgent(r.Context(), id, a, text)
				if err != nil {
					fail(w, err)
					return
				}
				reply.write(w)
				return
			}
			if _, err := s.Ensure(r.Context(), id); err != nil {
				fail(w, err)
				return
			}
			promptDesk(r.Context(), id, text).write(w)
		}),
		"POST " + base + "/agents/{name}/start": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !known(w, r) {
				return
			}
			a, ok := agent(w, r.PathValue("name"))
			if !ok {
				return
			}
			id := r.PathValue("projectId")
			var err error
			if a == DeskAgent {
				_, err = s.Ensure(r.Context(), id)
			} else {
				err = s.StartAgent(r.Context(), id, a)
			}
			if err != nil {
				fail(w, err)
				return
			}
			list, err := s.ListAgents(r.Context(), id)
			if err != nil {
				fail(w, err)
				return
			}
			for _, v := range list {
				if v.Name == a.Name {
					app.JSON(w, http.StatusOK, v)
					return
				}
			}
		}),
		"GET " + base + "/agents/{name}/last-answer": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !known(w, r) {
				return
			}
			a, ok := agent(w, r.PathValue("name"))
			if !ok {
				return
			}
			id := r.PathValue("projectId")
			if a != DeskAgent {
				s.AgentLastAnswer(r.Context(), id, a).write(w)
				return
			}
			s.relay(r.Context(), id, http.MethodGet, deskLastAnswer, nil, true).write(w)
		}),
		// Java gap, mirrored: an agent token reads any project's trigger
		// messages (ProjectDeskTriggersController.java:235-242, list, binds
		// no project).
		"GET " + base + "/desk-triggers": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := 20
			if raw, set := r.URL.Query()["limit"]; set {
				n, err := strconv.Atoi(raw[0])
				if err != nil || n < 1 || n > 100 {
					fail(w, app.Errorf(http.StatusBadRequest, "limit must be between 1 and 100, was %s", raw[0]))
					return
				}
				limit = n
			}
			id := r.PathValue("projectId")
			if err := s.exists(r.Context(), id); err != nil {
				fail(w, err)
				return
			}
			list, err := s.triggerMessages(r.Context(), id, limit)
			if err != nil {
				fail(w, err)
				return
			}
			app.JSON(w, http.StatusOK, map[string][]triggerMessage{"messages": list})
		}),
		"GET " + prefix + "/pins": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.JSON(w, http.StatusOK, struct {
				GeneratedAt string `json:"generatedAt"`
				Pins        []pin  `json:"pins"`
			}{events.Instant(s.D.Clock()), pins(s.D.Config.Desk)})
		}),
	}
}

// exists is nil for a project that exists, its 404 otherwise.
func (s *Service) exists(ctx context.Context, id string) error {
	_, err := s.q().GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return projects.NotFound(id)
	}
	return err
}

// pin is one image a launch by this service would pull (Java
// PinsController.LaunchPin).
type pin struct {
	Image    string `json:"image"`
	Version  string `json:"version"`
	Launches string `json:"launches"`
}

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
		out = append(out, pin{registryRelative(repo), version, p.launches})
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

// triggerMessage is one desk trigger window (Java
// ProjectDeskTriggersController.Message).
type triggerMessage struct {
	ID            string         `json:"id"`
	State         string         `json:"state"`
	OpenedAt      string         `json:"openedAt"`
	ClosesAt      string         `json:"closesAt"`
	ClosedAt      *string        `json:"closedAt"`
	AcceptedAt    *string        `json:"acceptedAt"`
	Attempts      int32          `json:"attempts"`
	LastStatus    *int32         `json:"lastStatus"`
	LastDetail    *string        `json:"lastDetail"`
	CommandID     *string        `json:"commandId"`
	QueuePosition *int32         `json:"queuePosition"`
	SentAt        *string        `json:"sentAt"`
	NudgedAt      *string        `json:"nudgedAt"`
	ConfirmedAt   *string        `json:"confirmedAt"`
	Issue         *string        `json:"issue"`
	Message       *string        `json:"message"`
	Events        []triggerEvent `json:"events"`
}

type triggerEvent struct {
	Source        string  `json:"source"`
	ItemRef       string  `json:"itemRef"`
	ItemID        *string `json:"itemId"`
	Label         *string `json:"label"`
	Cause         *string `json:"cause"`
	CommentID     *string `json:"commentId"`
	EventID       string  `json:"eventId"`
	OccurredAt    string  `json:"occurredAt"`
	DroppedAt     *string `json:"droppedAt"`
	DroppedReason *string `json:"droppedReason"`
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
			Label: e.Label, Cause: e.Cause, CommentID: e.CommentID, EventID: e.EventID, OccurredAt: events.Instant(e.OccurredAt),
			DroppedAt: events.InstantPtr(e.DroppedAt), DroppedReason: e.DroppedReason})
	}
	out := make([]triggerMessage, 0, len(windows))
	for _, win := range windows {
		evs := byWindow[win.ID]
		if evs == nil {
			evs = []triggerEvent{}
		}
		out = append(out, triggerMessage{ID: win.ID, State: win.State, OpenedAt: events.Instant(win.OpenedAt),
			ClosesAt: events.Instant(win.ClosesAt), ClosedAt: events.InstantPtr(win.ClosedAt), AcceptedAt: events.InstantPtr(win.AcceptedAt),
			Attempts: win.Attempts, LastStatus: win.LastStatus, LastDetail: win.LastDetail, CommandID: win.CommandID,
			QueuePosition: win.QueuePosition, SentAt: events.InstantPtr(win.SentAt), NudgedAt: events.InstantPtr(win.NudgedAt),
			ConfirmedAt: events.InstantPtr(win.ConfirmedAt), Issue: win.Issue, Message: win.Message, Events: evs})
	}
	return out, nil
}
