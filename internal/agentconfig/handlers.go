package agentconfig

import (
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

const prefix = "/projects/api"

// Handlers are the agent configuration APIs, keyed "METHOD path" as the
// route table names them.
func Handlers(d *app.Deps) map[string]http.Handler {
	s := Service{D: d}
	answer := func(w http.ResponseWriter, status int, out any, err error) {
		if err != nil {
			app.WriteError(w, d.Log, err)
			return
		}
		app.JSON(w, status, out)
	}
	h := map[string]http.HandlerFunc{
		// AgentSurfaceConfigurationController.
		"GET " + prefix + "/agent-surfaces": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.Surfaces(r.Context())
			answer(w, http.StatusOK, struct {
				Surfaces       []Configuration `json:"surfaces"`
				BuiltInServers []string        `json:"builtInServers"`
			}{list, agentdefaults.BuiltInServers()}, err)
		},
		"GET " + prefix + "/agent-surfaces/{surface}": func(w http.ResponseWriter, r *http.Request) {
			c, err := s.Surface(r.Context(), r.PathValue("surface"))
			answer(w, http.StatusOK, c, err)
		},
		"PUT " + prefix + "/agent-surfaces/{surface}": func(w http.ResponseWriter, r *http.Request) {
			var req SurfaceRequest
			if err := app.ReadJSON(r, &req); err != nil {
				answer(w, 0, nil, err)
				return
			}
			c := caller.From(r.Context())
			key := r.PathValue("surface")
			if err := deskAdminMayEdit(c, key); err != nil {
				answer(w, 0, nil, err)
				return
			}
			wanted, err := s.Validated(r.Context(), key, req)
			if err != nil {
				answer(w, 0, nil, err)
				return
			}
			saved, err := s.Save(r.Context(), key, wanted, changedBy(c))
			answer(w, http.StatusOK, saved, err)
		},
		"GET " + prefix + "/agent-surfaces/{surface}/revisions": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.History(r.Context(), r.PathValue("surface"))
			answer(w, http.StatusOK, map[string]any{"revisions": list}, err)
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}

// deskAdminMayEdit: the delivery desk (qits:desk-admin, whatever else the
// token holds) never edits its own brief, project.delivery, nor the
// development guide, which is part of every brief (Java
// AgentSurfaceConfigurationController.update). The key is compared trimmed
// and in any case.
func deskAdminMayEdit(c caller.Caller, key string) error {
	if !c.Has(caller.DeskAdmin) {
		return nil
	}
	k := strings.ToLower(wording.Trim(key))
	if k == agentdefaults.ProjectDelivery {
		return app.Errorf(http.StatusForbidden, "The delivery desk never edits its own brief: project.delivery is a person's.")
	}
	if agentdefaults.IsGuideKey(k) {
		return app.Errorf(http.StatusForbidden, "The delivery desk never edits the development guide: it is part of its brief.")
	}
	return nil
}
