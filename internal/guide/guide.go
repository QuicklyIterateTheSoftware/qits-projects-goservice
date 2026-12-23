// Package guide serves the development guide (Java DevelopmentGuideController):
// one Markdown text per kind of caller, detected from the bearer or named
// with ?for=. Its parts are agent configuration surfaces (guide.<variant>
// and guide.flow) and each holder's brief is its surface's live prompt, so
// an edit there shows here (Java DevelopmentGuideService).
package guide

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// Variant is one kind of caller the guide is written for.
type Variant struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// holder is the surface whose prompt is the holder's brief, shown under
	// "## Your brief" (Java DevelopmentGuideDefaults.HOLDER_SURFACE).
	holder string
}

// Variants in the Java order.
var Variants = []Variant{
	{Name: "workstation", Description: "A person on a workstation: sign-in, Git, registries, builds and releases."},
	{Name: "agent", Description: "A workspace agent: its brief and the development flow.", holder: agentdefaults.TicketDispatch},
	{Name: "desk", Description: "The delivery desk: its brief and the development flow.", holder: agentdefaults.ProjectDelivery},
	{Name: "refinement", Description: "A refinement room: its brief and the development flow.", holder: agentdefaults.ProjectWork},
	{Name: "project-agent", Description: "A long-running project agent: picking, holding and waiting on work, then the development flow."},
	// No token says that its agent is ad-hoc, so Detect never picks this one: the CLI of an ad-hoc
	// workspace asks for it (qits-4753).
	{Name: "adhoc", Description: "An ad-hoc agent that a person leads from a terminal: it takes work only when asked, then the development flow."},
}

func find(name string) (Variant, bool) {
	for _, v := range Variants {
		if v.Name == name {
			return v, true
		}
	}
	return Variant{}, false
}

// Detect is the variant the caller is: the desk, a refinement room (an
// entity claim), a project agent, a workspace agent, else a workstation.
func Detect(c caller.Caller) string {
	switch {
	case c.Has(caller.Desk):
		return "desk"
	case c.Claim(caller.ClaimEntity) != "":
		return "refinement"
	case c.IsProjectAgent():
		return "project-agent"
	case c.HasAny(caller.Agent, caller.AdminAgent):
		return "agent"
	}
	return "workstation"
}

// Render is a variant's Markdown: its part, the holder's brief where it has
// a holder, then the flow for every variant but the workstation, each
// stripped and left out when blank; domain replaces "<domain>" when set.
// adminAgent adds to the ad-hoc guide what an admin agent has to know.
func Render(ctx context.Context, s agentconfig.Service, v Variant, domain string, adminAgent bool) (string, error) {
	var parts []string
	add := func(prefix, text string) {
		if t := wording.Strip(text); t != "" {
			parts = append(parts, prefix+t)
		}
	}
	part, err := s.Surface(ctx, agentdefaults.GuideKey(v.Name))
	if err != nil {
		return "", err
	}
	add("", part.SystemPrompt)
	if adminAgent && v.Name == "adhoc" {
		add("", agentdefaults.AdhocAdmin)
	}
	if v.holder != "" {
		holder, err := s.Surface(ctx, v.holder)
		if err != nil {
			return "", err
		}
		brief := holder.SystemPrompt
		if wording.Strip(brief) == "" {
			brief = holder.InitialPrompt
		}
		add("## Your brief\n\n", brief)
	}
	if v.Name != "workstation" {
		flow, err := s.Surface(ctx, agentdefaults.FlowKey)
		if err != nil {
			return "", err
		}
		add("", flow.SystemPrompt)
	}
	md := strings.Join(parts, "\n\n") + "\n"
	if d := wording.Strip(domain); d != "" {
		md = strings.ReplaceAll(md, "<domain>", d)
	}
	return md, nil
}

// Hash is the first 16 hex digits of the Markdown's SHA-256.
func Hash(md string) string {
	sum := sha256.Sum256([]byte(md))
	return hex.EncodeToString(sum[:])[:16]
}

// RenderHash is the hash of variant's guide as it renders now (Java
// DevelopmentGuideService.renderHash); "" when it cannot be rendered.
func RenderHash(ctx context.Context, d *app.Deps, variant string) string {
	v, ok := find(variant)
	if !ok {
		return ""
	}
	md, err := Render(ctx, agentconfig.Service{D: d}, v, d.Config.Domain, false)
	if err != nil {
		return ""
	}
	return Hash(md)
}

// Pointer is the brief pointer before a prompt to the desk (Java
// DeskBrief.pointer); hash is the desk guide's hash, "" when not known.
func Pointer(hash string) string {
	if hash == "" {
		return "Run `qits help guide` and follow your brief. `qits help guide --hash-only` prints its current hash:" +
			" re-read the guide only when that differs from the hash you last read."
	}
	return "Run `qits help guide` and follow your brief. Its guide-hash is " + hash + ": re-read the guide only when that" +
		" differs from the hash you last read."
}

// answer is a guide, its members in the order Java writes them.
type answer struct {
	Variant  string `json:"variant"`
	Detected bool   `json:"detected"`
	Markdown string `json:"markdown"`
	Hash     string `json:"hash"`
}

// Handlers are the guide APIs.
func Handlers(d *app.Deps) map[string]http.Handler {
	return map[string]http.Handler{
		"GET /projects/api/guide": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			wanted := r.URL.Query().Get("for")
			detected := strings.TrimSpace(wanted) == ""
			name := strings.ToLower(strings.TrimSpace(wanted))
			if detected {
				name = Detect(caller.From(r.Context()))
			}
			v, ok := find(name)
			if !ok {
				known := make([]string, len(Variants))
				for i, v := range Variants {
					known[i] = v.Name
				}
				app.Fail(w, http.StatusBadRequest, "Unknown guide variant: "+wanted+" (known: "+strings.Join(known, ", ")+")")
				return
			}
			md, err := Render(r.Context(), agentconfig.Service{D: d}, v, d.Config.Domain,
				caller.From(r.Context()).Has(caller.AdminAgent))
			if err != nil {
				app.WriteError(w, r, d.Log, err)
				return
			}
			app.JSON(w, http.StatusOK, answer{Variant: v.Name, Detected: detected, Markdown: md, Hash: Hash(md)})
		}),
		"GET /projects/api/guide/variants": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			app.JSON(w, http.StatusOK, map[string]any{"variants": Variants})
		}),
	}
}
