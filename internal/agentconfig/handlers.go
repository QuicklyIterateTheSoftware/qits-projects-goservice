package agentconfig

import (
	"bytes"
	"encoding/json"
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
	answer := func(w http.ResponseWriter, r *http.Request, status int, out any, err error) {
		if err != nil {
			app.WriteError(w, r, d.Log, err)
			return
		}
		app.JSON(w, status, out)
	}
	h := map[string]http.HandlerFunc{
		// AgentSurfaceConfigurationController.
		"GET " + prefix + "/agent-surfaces": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.Surfaces(r.Context())
			answer(w, r, http.StatusOK, struct {
				Surfaces       []Configuration `json:"surfaces"`
				BuiltInServers []string        `json:"builtInServers"`
			}{list, agentdefaults.BuiltInServers()}, err)
		},
		"GET " + prefix + "/agent-surfaces/{surface}": func(w http.ResponseWriter, r *http.Request) {
			c, err := s.Surface(r.Context(), r.PathValue("surface"))
			answer(w, r, http.StatusOK, c, err)
		},
		"PUT " + prefix + "/agent-surfaces/{surface}": func(w http.ResponseWriter, r *http.Request) {
			var req SurfaceRequest
			if err := app.ReadJSON(r, &req); err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			c := caller.From(r.Context())
			key := r.PathValue("surface")
			if err := deskAdminMayEdit(c, key); err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			wanted, err := s.Validated(r.Context(), key, req)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			saved, err := s.Save(r.Context(), key, wanted, changedBy(c))
			answer(w, r, http.StatusOK, saved, err)
		},
		"GET " + prefix + "/agent-surfaces/{surface}/revisions": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.History(r.Context(), r.PathValue("surface"))
			answer(w, r, http.StatusOK, map[string]any{"revisions": list}, err)
		},
		// AgentMcpCatalogController.
		"GET " + prefix + "/agent-mcp-catalog": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.Catalog(r.Context())
			answer(w, r, http.StatusOK, struct {
				Entries      []CatalogEntry `json:"entries"`
				ReservedKeys []string       `json:"reservedKeys"`
			}{list, agentdefaults.ReservedServerKeys()}, err)
		},
		"GET " + prefix + "/agent-mcp-catalog/{key}": func(w http.ResponseWriter, r *http.Request) {
			e, err := s.Entry(r.Context(), r.PathValue("key"))
			answer(w, r, http.StatusOK, e, err)
		},
		"PUT " + prefix + "/agent-mcp-catalog/{key}": func(w http.ResponseWriter, r *http.Request) {
			var req EntryRequest
			if err := app.ReadJSON(r, &req); err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			e, err := s.SaveEntry(r.Context(), r.PathValue("key"), req, changedBy(caller.From(r.Context())))
			answer(w, r, http.StatusOK, e, err)
		},
		"DELETE " + prefix + "/agent-mcp-catalog/{key}": func(w http.ResponseWriter, r *http.Request) {
			noContent(w, r, d, s.DeleteEntry(r.Context(), r.PathValue("key")))
		},
		"GET " + prefix + "/agent-mcp-catalog/credentials": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.Credentials(r.Context())
			answer(w, r, http.StatusOK, map[string]any{"credentials": list}, err)
		},
		"PUT " + prefix + "/agent-mcp-catalog/credentials/{key}": func(w http.ResponseWriter, r *http.Request) {
			value, err := credentialBody(r)
			if err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			c, err := s.SetCredential(r.Context(), r.PathValue("key"), value, changedBy(caller.From(r.Context())))
			answer(w, r, http.StatusOK, c, err)
		},
		"DELETE " + prefix + "/agent-mcp-catalog/credentials/{key}": func(w http.ResponseWriter, r *http.Request) {
			noContent(w, r, d, s.DeleteCredential(r.Context(), r.PathValue("key")))
		},
		// AgentCapabilityController.
		"GET " + prefix + "/agent-capabilities": func(w http.ResponseWriter, r *http.Request) {
			list, err := s.Capabilities(r.Context())
			answer(w, r, http.StatusOK, map[string]any{"harnesses": list}, err)
		},
		"PUT " + prefix + "/agent-capabilities": func(w http.ResponseWriter, r *http.Request) {
			var req CapabilityReport
			if err := app.ReadJSON(r, &req); err != nil {
				answer(w, r, 0, nil, err)
				return
			}
			n, err := s.Record(r.Context(), req)
			answer(w, r, http.StatusOK, map[string]any{"recorded": n}, err)
		},
		// AgentConfigurationController: the readout, never a credential value
		// (qits-3435).
		"GET " + prefix + "/agent-configuration": func(w http.ResponseWriter, r *http.Request) {
			doc, err := s.Readout(r.Context())
			answer(w, r, http.StatusOK, doc, err)
		},
		// AgentConfigurationController: the resolved document carrying MCP
		// credentials, strictly for qits:system.
		"GET " + prefix + "/agent-configuration/document": func(w http.ResponseWriter, r *http.Request) {
			doc, err := s.DocumentForSpec(r.Context())
			answer(w, r, http.StatusOK, doc, err)
		},
	}
	out := make(map[string]http.Handler, len(h))
	for k, f := range h {
		out[k] = f
	}
	return out
}

// noContent answers 204, or the error.
func noContent(w http.ResponseWriter, r *http.Request, d *app.Deps, err error) {
	if err != nil {
		app.WriteError(w, r, d.Log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// credentialBody is the value of a credential's body, nil for none. A body
// that is no JSON object of a string value is a 400 that quotes nothing of
// it: a decoder's message may carry a character of the secret.
func credentialBody(r *http.Request) (*string, error) {
	raw, err := app.ReadBody(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Value *string `json:"value"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &body) != nil {
		return nil, badRequest("The request body is not a JSON object with a string value.")
	}
	return body.Value, nil
}

// deskAdminMayEdit: the delivery desk (qits:desk-admin without a wider
// role, caller.IsDeskAdmin) never edits its own brief, project.delivery, nor
// the development guide, which is part of every brief (Java
// AgentSurfaceConfigurationController.update). A token holding qits:admin,
// qits:admin-agent or qits:system beside it is judged by the wider role
// (qits-3436). The key is compared trimmed and in any case.
func deskAdminMayEdit(c caller.Caller, key string) error {
	if !c.IsDeskAdmin() {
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
