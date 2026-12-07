// Package guide serves the development guide (Java DevelopmentGuideController):
// one Markdown text per kind of caller, detected from the bearer or named
// with ?for=. The texts are the Java service's, copied word for word.
package guide

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

//go:embed texts/*.md
var texts embed.FS

func text(name string) string {
	b, err := texts.ReadFile("texts/" + name + ".md")
	if err != nil {
		panic(err) // embedded at build time
	}
	return string(b)
}

// Variant is one kind of caller the guide is written for.
type Variant struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	part        string
	// brief is the holder's brief shown under "## Your brief": the shipped
	// default of the agent configuration surface (qits-3394 makes it
	// editable).
	brief string
}

// Variants in the Java order.
var Variants = []Variant{
	{Name: "workstation", Description: "A person on a workstation: sign-in, Git, registries, builds and releases.", part: "workstation"},
	{Name: "agent", Description: "A workspace agent: its brief and the development flow.", part: "agent", brief: "brief-agent"},
	{Name: "desk", Description: "The delivery desk: its brief and the development flow.", part: "desk", brief: "brief-desk"},
	{Name: "refinement", Description: "A refinement room: its brief and the development flow.", part: "refinement"},
	{Name: "project-agent", Description: "A long-running project agent: picking, holding and waiting on work, then the development flow.", part: "project-agent"},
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

// Render is a variant's Markdown; domain replaces "<domain>" when set.
func Render(v Variant, domain string) string {
	parts := []string{strings.TrimSpace(text(v.part))}
	if v.brief != "" {
		if b := strings.TrimSpace(text(v.brief)); b != "" {
			parts = append(parts, "## Your brief\n\n"+b)
		}
	}
	if v.Name != "workstation" {
		parts = append(parts, strings.TrimSpace(text("flow")))
	}
	md := strings.Join(parts, "\n\n") + "\n"
	if d := strings.TrimSpace(domain); d != "" {
		md = strings.ReplaceAll(md, "<domain>", d)
	}
	return md
}

// Hash is the first 16 hex digits of the Markdown's SHA-256.
func Hash(md string) string {
	sum := sha256.Sum256([]byte(md))
	return hex.EncodeToString(sum[:])[:16]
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
			md := Render(v, d.Config.Domain)
			app.JSON(w, http.StatusOK, answer{Variant: v.Name, Detected: detected, Markdown: md, Hash: Hash(md)})
		}),
		"GET /projects/api/guide/variants": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			app.JSON(w, http.StatusOK, map[string]any{"variants": Variants})
		}),
	}
}
