package agentconfig

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// CatalogEntry is an external MCP server of the catalog. It carries the key
// of its credential, never the value.
type CatalogEntry = agentdefaults.CatalogEntry

func toEntry(row store.AgentMcpCatalogEntry, attachedBy []string) CatalogEntry {
	return CatalogEntry{Key: row.CatalogKey, DisplayName: row.DisplayName, URL: row.Url, HeaderName: row.HeaderName,
		CredentialKey: row.CredentialKey, AllowedTools: decodeLines(row.AllowedTools), AttachedBy: attachedBy}
}

// attachedTo are the catalog entries a surface attaches, in order, each
// without its attachedBy. An attachment whose entry is gone (a hand edit or
// a restore) is skipped with a warning rather than failing the read.
func (s Service) attachedTo(ctx context.Context, q *store.Queries, surface string) ([]CatalogEntry, error) {
	attachments, err := q.ListSurfaceExternalAttachments(ctx, surface)
	if err != nil {
		return nil, err
	}
	out := []CatalogEntry{}
	for _, a := range attachments {
		row, err := q.GetCatalogEntry(ctx, a.CatalogKey)
		if errors.Is(err, pgx.ErrNoRows) {
			s.log().Warn("a surface attaches an MCP catalog entry that no longer exists; ignoring it",
				"surface", a.SurfaceKey, "entry", a.CatalogKey)
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, toEntry(row, []string{}))
	}
	return out, nil
}

// knownKeys are the catalog's keys, in order.
func (s Service) knownKeys(ctx context.Context, q *store.Queries) ([]string, error) {
	rows, err := q.ListCatalogEntries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.CatalogKey
	}
	return out, nil
}

// surfacesAttaching are the surfaces that attach an entry, each once.
func surfacesAttaching(ctx context.Context, q *store.Queries, key string) ([]string, error) {
	rows, err := q.ListCatalogKeyAttachments(ctx, key)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range rows {
		if !slices.Contains(out, r.SurfaceKey) {
			out = append(out, r.SurfaceKey)
		}
	}
	return out, nil
}

// errNoEntry: the catalog holds no entry under the key.
var errNoEntry = errors.New("no such MCP catalog entry")

// entry is one catalog entry with the surfaces attaching it; errNoEntry
// when there is none.
func (s Service) entry(ctx context.Context, q *store.Queries, key string) (CatalogEntry, error) {
	row, err := q.GetCatalogEntry(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return CatalogEntry{}, errNoEntry
	}
	if err != nil {
		return CatalogEntry{}, err
	}
	attached, err := surfacesAttaching(ctx, q, key)
	if err != nil {
		return CatalogEntry{}, err
	}
	return toEntry(row, attached), nil
}

// The catalog's rules (Java AgentMcpCatalog).
var (
	catalogKeyPattern    = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,62}[a-z0-9])?$`)
	credentialKeyPattern = regexp.MustCompile(`^env\.[A-Za-z_][A-Za-z0-9_]*$`)
	headerNamePattern    = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+._|~^-]+$`)
	refusedHeaders       = []string{"host", "content-length"}
)

const (
	// credentialsSegment is the path the credentials are set under, so no
	// entry may take it as its key.
	credentialsSegment = "credentials"
	maxURL             = 2000
	maxDisplayName     = 200
)

// javaLength is s's length as Java counts it: UTF-16 code units.
func javaLength(s string) int { return len(utf16.Encode([]rune(s))) }

func requireCatalogKey(key *string) (string, error) {
	if wording.Blank(key) {
		return "", badRequest("A catalog key is required")
	}
	k := wording.Trim(*key)
	reserved := agentdefaults.ReservedServerKeys()
	if slices.Contains(reserved, strings.ToLower(k)) {
		return "", badRequest("`" + k + "` is a reserved MCP server key (" + strings.Join(reserved, ", ") +
			" belong to this platform, now or before). An external entry under one of those names would silently" +
			" replace the platform's own server in the rendered mcpServers object, or be refused by a harness that" +
			" still reserves it.")
	}
	if k == credentialsSegment {
		return "", badRequest("`" + credentialsSegment + "` is not a catalog key: /agent-mcp-catalog/" + credentialsSegment +
			" is where the credentials an entry references are set, so an entry under that name could never be read back.")
	}
	if !catalogKeyPattern.MatchString(k) {
		return "", badRequest("Not a valid catalog key: " + k + ". It must be lower case, start with a letter, end with a" +
			" letter or a digit, and hold only letters, digits and dashes in between — it is rendered as an object key" +
			" into a shell argument.")
	}
	return k, nil
}

func requireDisplayName(name *string) (string, error) {
	if wording.Blank(name) {
		return "", badRequest("A display name is required")
	}
	n := wording.Trim(*name)
	if javaLength(n) > maxDisplayName {
		return "", badRequest(fmt.Sprintf("The display name is longer than %d characters", maxDisplayName))
	}
	return n, nil
}

// uriRefused are the characters Java's URI refuses unescaped; control
// characters too.
const uriRefused = " \"<>\\^`{|}"

func requireURL(raw *string) (string, error) {
	if wording.Blank(raw) {
		return "", badRequest("A URL is required")
	}
	u := wording.Trim(*raw)
	if javaLength(u) > maxURL {
		return "", badRequest(fmt.Sprintf("The URL is longer than %d characters", maxURL))
	}
	parsed, err := url.Parse(u)
	if err == nil && strings.ContainsFunc(u, func(r rune) bool { return r < ' ' || r == 0x7f || strings.ContainsRune(uriRefused, r) }) {
		err = errors.New("illegal character in URL")
	}
	if err != nil {
		return "", badRequest("Not a valid URL: " + u + " (" + err.Error() + ")")
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return "", badRequest("Not an http(s) URL: " + u + ". Catalog entries are URL-transport only — Kimi carries" +
			" servers over ACP as (key, url, tools) with no place for a stdio command.")
	}
	if strings.TrimSpace(parsed.Hostname()) == "" {
		return "", badRequest("The URL names no host: " + u)
	}
	return u, nil
}

func requireHeaderName(name *string) (string, error) {
	if wording.Blank(name) {
		return "", nil
	}
	h := wording.Trim(*name)
	if !headerNamePattern.MatchString(h) {
		return "", badRequest("Not a valid header name: " + h + ". It must be a single HTTP token.")
	}
	if slices.Contains(refusedHeaders, strings.ToLower(h)) {
		return "", badRequest("`" + h + "` is not a header a catalog entry may set — it steers the transport.")
	}
	return h, nil
}

func requireCredentialKey(key *string) (string, error) {
	if wording.Blank(key) {
		return "", badRequest("A credential key is required")
	}
	k := wording.Trim(*key)
	if !credentialKeyPattern.MatchString(k) {
		return "", badRequest("Not a valid credential key: " + k + ". It is spelled `env.<VAR>`: after `env.` it starts" +
			" with a letter or an underscore and holds only letters, digits and underscores.")
	}
	return k, nil
}

// requireCredentialPair: a header and a credential key go together.
func requireCredentialPair(header, key string) error {
	if (header != "") != (wording.Strip(key) != "") {
		return badRequest("A header name and a credential key go together: set both, or neither. A header with no key" +
			" would render an empty credential and a key with no header would render nowhere — either is a server that" +
			" 401s on the agent's first tool call.")
	}
	if wording.Strip(key) == "" {
		return nil
	}
	_, err := requireCredentialKey(&key)
	return err
}

// Catalog is every entry, in key order, each with the surfaces attaching it.
func (s Service) Catalog(ctx context.Context) ([]CatalogEntry, error) {
	q := s.q()
	attachments, err := q.ListExternalAttachments(ctx)
	if err != nil {
		return nil, err
	}
	attachedBy := map[string][]string{}
	for _, a := range attachments {
		attachedBy[a.CatalogKey] = append(attachedBy[a.CatalogKey], a.SurfaceKey)
	}
	rows, err := q.ListCatalogEntries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CatalogEntry, len(rows))
	for i, r := range rows {
		by := attachedBy[r.CatalogKey]
		if by == nil {
			by = []string{}
		}
		out[i] = toEntry(r, by)
	}
	return out, nil
}

// Entry is one entry; a 404 when there is none.
func (s Service) Entry(ctx context.Context, key string) (CatalogEntry, error) {
	if wording.Strip(key) == "" {
		return CatalogEntry{}, badRequest("A catalog key is required")
	}
	e, err := s.entry(ctx, s.q(), wording.Trim(key))
	if err != nil && errors.Is(err, errNoEntry) {
		return CatalogEntry{}, notFound("No MCP catalog entry: " + key)
	}
	return e, err
}

// EntryRequest is an entry as the editor sets it (Java CatalogEntryRequest).
type EntryRequest struct {
	DisplayName   *string   `json:"displayName"`
	URL           *string   `json:"url"`
	HeaderName    *string   `json:"headerName"`
	CredentialKey *string   `json:"credentialKey"`
	AllowedTools  []*string `json:"allowedTools"`
}

// SaveEntry creates or replaces an entry. Its credential key must name a
// credential that is set: the entry holds the key, never the value.
func (s Service) SaveEntry(ctx context.Context, key string, r EntryRequest, by *string) (CatalogEntry, error) {
	k, err := requireCatalogKey(&key)
	if err != nil {
		return CatalogEntry{}, err
	}
	header, err := requireHeaderName(r.HeaderName)
	if err != nil {
		return CatalogEntry{}, err
	}
	reference := wording.Trim(valueOr(r.CredentialKey))
	if err := requireCredentialPair(header, reference); err != nil {
		return CatalogEntry{}, err
	}
	u, err := requireURL(r.URL)
	if err != nil {
		return CatalogEntry{}, err
	}
	name, err := requireDisplayName(r.DisplayName)
	if err != nil {
		return CatalogEntry{}, err
	}
	tools := make([]string, len(r.AllowedTools))
	for i, t := range r.AllowedTools {
		tools[i] = orNull(t)
	}
	var out CatalogEntry
	err = s.inTx(ctx, func(q *store.Queries) error {
		if wording.Strip(reference) != "" {
			_, set, err := credentialValue(ctx, q, reference)
			if err != nil {
				return err
			}
			if !set {
				return badRequest("No credential is set under `" + reference + "`. Set it first with `qits agent-mcp" +
					" credentials set --key " + reference + "` (the value on stdin) — this catalog stores a reference and" +
					" never the value, so an entry pointing at nothing would fail every container provision that attaches it.")
			}
		}
		if err := q.UpsertCatalogEntry(ctx, store.UpsertCatalogEntryParams{CatalogKey: k, DisplayName: name, Url: u,
			HeaderName: header, CredentialKey: reference, AllowedTools: encodeLines(tools), UpdatedBy: by,
			CreatedAt: s.D.Clock()}); err != nil {
			return err
		}
		out, err = s.entry(ctx, q, k)
		return err
	})
	return out, err
}

// DeleteEntry removes an entry no surface attaches.
func (s Service) DeleteEntry(ctx context.Context, key string) error {
	if wording.Strip(key) == "" {
		return badRequest("A catalog key is required")
	}
	k := wording.Trim(key)
	return s.inTx(ctx, func(q *store.Queries) error {
		if _, err := s.entry(ctx, q, k); err != nil {
			if errors.Is(err, errNoEntry) {
				return notFound("No MCP catalog entry: " + k)
			}
			return err
		}
		attached, err := surfacesAttaching(ctx, q, k)
		if err != nil {
			return err
		}
		if len(attached) > 0 {
			return badRequest("`" + k + "` is still attached by " + strings.Join(attached, ", ") + ". Detach it from those" +
				" surfaces first — deleting it here would leave them naming a server that does not exist.")
		}
		return q.DeleteCatalogEntry(ctx, k)
	})
}
