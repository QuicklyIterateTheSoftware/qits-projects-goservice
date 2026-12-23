package desk

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// Failure codes a desk's failure detail starts with (Java FrontDeskSpecs and
// FrontDesks).
const (
	EdgePlaneUnconfigured = "EDGE_PLANE_UNCONFIGURED"
	TokenUnavailable      = "TOKEN_UNAVAILABLE"
	TargetRefused         = "TARGET_REFUSED"
)

// claudeMount is where the shared agent home is mounted in a desk.
const claudeMount = "/claude-home"

// trustAnchorsEnv is the trust anchors' name; it never enters the hash.
const trustAnchorsEnv = "QITS_TRUST_ANCHORS"

// edgeUnconfigured is the refusal of a domain a desk cannot dial.
type edgeUnconfigured struct{ domain string }

func (e edgeUnconfigured) Error() string {
	return EdgePlaneUnconfigured + ": qits-projects knows no public dotted domain (QITS_DOMAIN is '" + e.domain +
		"'), so a front desk has no edge address to dial"
}

// domainOf is the public dotted domain a desk dials, or edgeUnconfigured
// (Java FrontDeskSpecs.domainOf).
func domainOf(domain string) (string, error) {
	folded := strings.Trim(strings.ToLower(strings.TrimSpace(domain)), ".")
	if folded == "" || !strings.Contains(folded, ".") || folded == "localhost" || strings.HasSuffix(folded, ".localhost") {
		return "", edgeUnconfigured{strings.TrimSpace(domain)}
	}
	return folded, nil
}

func host(app, domain string) string { return app + ".qits." + domain }

// image is the desk's image reference: repo:version, the registry host
// spelled as this platform's edge names it (Java FrontDeskSpecs.image).
func image(cfg config.Desk, domain string) (string, error) {
	d, err := domainOf(domain)
	if err != nil {
		return "", err
	}
	ref := cfg.AgentImageRepo + ":" + cfg.AgentImageVersion
	slash := strings.Index(ref, "/")
	if slash <= 0 {
		return ref, nil
	}
	registry := strings.ToLower(ref[:slash])
	spellings := []string{host("registry", d)}
	if i := strings.Index(cfg.AgentImageRepo, "/"); i > 0 {
		if first := strings.ToLower(cfg.AgentImageRepo[:i]); strings.ContainsAny(first, ".:") {
			spellings = append(spellings, first)
		}
	}
	for _, s := range spellings {
		if s == registry {
			return host("registry", d) + ref[slash:], nil
		}
	}
	return ref, nil
}

// canonical is a desk spec as Java writes it for its hash: sorted keys,
// nulls written. The spec's project is not in it: a desk's never changes, and
// one more member would change every desk's hash and so recreate its container.
type canonical struct {
	Cpus        *string           `json:"cpus"`
	Env         map[string]string `json:"env"`
	Image       string            `json:"image"`
	Memory      *string           `json:"memory"`
	MemorySwap  *string           `json:"memorySwap"`
	OomScoreAdj int               `json:"oomScoreAdj"`
	PidsLimit   *int64            `json:"pidsLimit"`
	User        string            `json:"user"`
}

// composed is a desk's spec, its canonical JSON and that JSON's hash. The
// JSON and the spec carry credentials: never log them, never put them in an
// event or an error.
type composed struct {
	spec systemleases.Spec
	json []byte
	hash string
}

func optional(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

// compose is the desk's spec for its row (Java FrontDeskSpecs.compose).
// document is the agent configuration document's JSON; nil sends none.
func compose(cfg config.Desk, domain string, p store.Project, row store.FrontDesk, document []byte) (composed, error) {
	d, err := domainOf(domain)
	if err != nil {
		return composed{}, err
	}
	img, err := image(cfg, domain)
	if err != nil {
		return composed{}, err
	}
	delivery := "off"
	if p.DeliveryEnabled {
		delivery = "on"
	}
	env := map[string]string{
		"QITS_PROJECTS_DAEMON_URL":           "wss://" + host("projects", d) + "/projects/daemon/" + p.ID,
		"QITS_PROJECTS_DAEMON_API_BASE_PATH": daemon.Base(p.ID),
		"QITS_PROJECTS_DAEMON_PROJECT_ID":    p.ID,
		"QITS_PROJECTS_DAEMON_REPO_NAME":     p.Slug + "-" + p.Slug,
		"QITS_PROJECTS_DAEMON_GIT_BASE":      "https://" + host("githost", d) + "/git",
		"QITS_PROJECTS_DAEMON_API_TOKEN":     cfg.DaemonAPIToken,
		"QITS_PROJECTS_DAEMON_API_PORT":      strconv.Itoa(cfg.DaemonAPIPort),
		"QITS_PROJECTS_DAEMON_HOOKS_PORT":    strconv.Itoa(cfg.HooksPort),
		"QITS_PROJECTS_DAEMON_CLAUDE_MOUNT":  claudeMount,
		"QITS_PROJECTS_DAEMON_LIFECYCLE":     p.FrontDeskLifecycle,
		"QITS_PROJECTS_DAEMON_DELIVERY":      delivery,
		"QITS_TOKEN":                         text(row.TokenValue),
		"QITS_TOKEN_SUBJECT":                 text(row.TokenSubject),
		"QITS_DOMAIN":                        d,
		"GIT_CONFIG_GLOBAL":                  "/etc/qits-gitconfig",
		"QITS_GIT_AUTH_HOST":                 host("githost", d),
		"QITS_PLATFORM_MCP_URL":              "https://" + host("mcp", d) + "/mcp",
		"GIT_AUTHOR_NAME":                    cfg.GitName,
		"GIT_AUTHOR_EMAIL":                   cfg.GitEmail,
		"GIT_COMMITTER_NAME":                 cfg.GitName,
		"GIT_COMMITTER_EMAIL":                cfg.GitEmail,
		"KIMI_CODE_HOME":                     claudeMount + "/.kimi-code",
		"MAVEN_OPTS":                         "-Dmaven.repo.local=/caches/m2",
		"npm_config_store_dir":               "/caches/pnpm/store",
		"QITS_WORKTREE_COMMANDS":             "false",
	}
	// Told only where it is not the domain's (qits-4830): another environment
	// is another spec, and that makes the desk's container anew.
	if cfg.GoModulePrefix != "" && cfg.GoModulePrefix != "qits."+d {
		env["QITS_GO_MODULE_PREFIX"] = cfg.GoModulePrefix
	}
	if tz := strings.TrimSpace(cfg.Timezone); tz != "" {
		env["TZ"] = tz
	}
	if cfg.ConfigurationPath != "" && document != nil {
		env["QITS_PROJECTS_DAEMON_AGENT_CONFIGURATION_PATH"] = cfg.ConfigurationPath
		env["QITS_PROJECTS_DAEMON_AGENT_CONFIGURATION"] = string(document)
	}
	c := canonical{Cpus: optional(cfg.Cpus), Env: env, Image: img, Memory: optional(cfg.Memory),
		MemorySwap: optional(cfg.Memory), OomScoreAdj: cfg.OomScoreAdj, PidsLimit: cfg.PidsLimit, User: cfg.User}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(c) // a struct of strings and numbers always encodes
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	sum := sha256.Sum256(raw)
	full := env
	if cfg.TrustAnchors != "" {
		full = make(map[string]string, len(env)+1)
		for k, v := range env {
			full[k] = v
		}
		full[trustAnchorsEnv] = cfg.TrustAnchors
	}
	oom := cfg.OomScoreAdj
	spec := systemleases.Spec{Image: img, Env: full, User: cfg.User, Project: p.ID, Limits: &systemleases.Limits{
		Memory: text(c.Memory), MemorySwap: text(c.MemorySwap), PidsLimit: cfg.PidsLimit, Cpus: text(c.Cpus), OomScoreAdj: &oom}}
	return composed{spec: spec, json: raw, hash: hex.EncodeToString(sum[:])}, nil
}

// text is *s, "" for nil.
func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
