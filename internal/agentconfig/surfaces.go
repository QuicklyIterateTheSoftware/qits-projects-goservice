package agentconfig

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// Configuration is what a surface runs as.
type Configuration = agentdefaults.Configuration

// requireSurfaceKey is the key trimmed; a 400 when blank.
func requireSurfaceKey(key string) (string, error) {
	if wording.Strip(key) == "" {
		return "", badRequest("surface is required")
	}
	return wording.Trim(key), nil
}

// Surfaces are every surface, resolved (Java listAll): the shipped ones in
// their order, then any other stored one in key order; a row where there is
// one, the shipped default where there is none. Guide parts are no surfaces.
func (s Service) Surfaces(ctx context.Context) ([]Configuration, error) {
	q := s.q()
	rows, err := q.ListSurfaceConfigurations(ctx)
	if err != nil {
		return nil, err
	}
	attachments, err := q.ListMcpAttachments(ctx)
	if err != nil {
		return nil, err
	}
	bySurface := map[string][]store.AgentSurfaceMcpAttachment{}
	for _, a := range attachments {
		bySurface[a.SurfaceKey] = append(bySurface[a.SurfaceKey], a)
	}
	stored := map[string]store.AgentSurfaceConfiguration{}
	keys := agentdefaults.Surfaces()
	for _, r := range rows {
		if agentdefaults.IsGuideKey(r.SurfaceKey) {
			continue
		}
		stored[r.SurfaceKey] = r
		if !slices.Contains(keys, r.SurfaceKey) {
			keys = append(keys, r.SurfaceKey)
		}
	}
	out := make([]Configuration, 0, len(keys))
	for _, k := range keys {
		row, ok := stored[k]
		if !ok {
			out = append(out, agentdefaults.Shipped(k))
			continue
		}
		external, err := s.attachedTo(ctx, q, k)
		if err != nil {
			return nil, err
		}
		out = append(out, toConfiguration(row, bySurface[k], external))
	}
	return out, nil
}

// Surface is one surface, resolved; an unknown one answers its shipped or
// the neutral default, never a 404.
func (s Service) Surface(ctx context.Context, key string) (Configuration, error) {
	key, err := requireSurfaceKey(key)
	if err != nil {
		return Configuration{}, err
	}
	return s.surface(ctx, s.q(), key)
}

func (s Service) surface(ctx context.Context, q *store.Queries, key string) (Configuration, error) {
	row, err := q.GetSurfaceConfiguration(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentdefaults.Shipped(key), nil
	}
	if err != nil {
		return Configuration{}, err
	}
	attachments, err := q.ListSurfaceMcpAttachments(ctx, key)
	if err != nil {
		return Configuration{}, err
	}
	external, err := s.attachedTo(ctx, q, key)
	if err != nil {
		return Configuration{}, err
	}
	return toConfiguration(row, attachments, external), nil
}

// normalizePlugins copies, deduplicates and sorts plugin ids, never nil.
func normalizePlugins(in []string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// toConfiguration is a stored surface with its attachments.
func toConfiguration(row store.AgentSurfaceConfiguration, attachments []store.AgentSurfaceMcpAttachment,
	external []agentdefaults.CatalogEntry) Configuration {
	servers := make([]agentdefaults.Attachment, 0, len(attachments))
	for _, a := range attachments {
		servers = append(servers, agentdefaults.Attachment{Server: a.ServerKey, NarrowProject: a.NarrowProject,
			NarrowRepository: a.NarrowRepository, NarrowWorkspace: a.NarrowWorkspace, ReadOnly: a.ReadOnly,
			AllowedTools: decodeLines(a.AllowedTools)})
	}
	harness, err := apigen.ParseAgentHarness(row.Harness)
	if err != nil {
		harness = apigen.AgentHarnessClaude
	}
	return Configuration{Surface: row.SurfaceKey, Harness: harness, Model: row.Model, Effort: row.Effort,
		RemoteControl: row.RemoteControl, PermissionMode: enum.Of(apigen.ParseAgentPermissionMode, row.PermissionMode), ActivityTracking: row.ActivityTracking,
		SystemPrompt: row.SystemPrompt, InitialPrompt: row.InitialPrompt, McpServers: servers,
		ExternalMcpServers: external, DisabledPlugins: normalizePlugins(row.DisabledPlugins),
		Shipped: false}
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	Revision = apigen.RevisionDto
)

// History is a surface's trail, newest first.
func (s Service) History(ctx context.Context, key string) ([]Revision, error) {
	key, err := requireSurfaceKey(key)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListSurfaceRevisions(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]Revision, len(rows))
	for i, r := range rows {
		out[i] = Revision{ID: r.ID, Surface: r.SurfaceKey, ChangedBy: r.ChangedBy, ChangedAt: events.Raw(r.ChangedAt), Snapshot: r.Snapshot}
	}
	return out, nil
}

// Save replaces a surface's configuration and appends a revision, in one
// transaction (Java save). by is nil for an unattributed write (the boot).
// A built-in attachment the editor sets carries no tools: it keeps the list
// the row held for that server, or none.
func (s Service) Save(ctx context.Context, key string, wanted Configuration, by *string) (Configuration, error) {
	key, err := requireSurfaceKey(key)
	if err != nil {
		return Configuration{}, err
	}
	var saved Configuration
	err = s.inTx(ctx, func(q *store.Queries) error {
		var err error
		saved, err = s.save(ctx, q, key, wanted, by)
		return err
	})
	return saved, err
}

func (s Service) save(ctx context.Context, q *store.Queries, key string, wanted Configuration, by *string) (Configuration, error) {
	now := s.D.Clock()
	// The row first: its lock holds a second write of the surface until this one ends.
	row := store.UpsertSurfaceConfigurationParams{SurfaceKey: key, Harness: wanted.Harness.String(), Model: wanted.Model,
		Effort: wanted.Effort, RemoteControl: wanted.RemoteControl, PermissionMode: wanted.PermissionMode.String(),
		ActivityTracking: wanted.ActivityTracking, SystemPrompt: wanted.SystemPrompt, InitialPrompt: wanted.InitialPrompt,
		DisabledPlugins: normalizePlugins(wanted.DisabledPlugins), UpdatedBy: by, CreatedAt: now}
	if err := q.UpsertSurfaceConfiguration(ctx, row); err != nil {
		return Configuration{}, err
	}
	existing, err := q.ListSurfaceMcpAttachments(ctx, key)
	if err != nil {
		return Configuration{}, err
	}
	kept := map[string]string{}
	for _, a := range existing {
		kept[a.ServerKey] = a.AllowedTools
	}
	if err := q.DeleteSurfaceMcpAttachments(ctx, key); err != nil {
		return Configuration{}, err
	}
	for i, a := range wanted.McpServers {
		tools := kept[a.Server]
		if len(a.AllowedTools) > 0 {
			tools = encodeLines(a.AllowedTools)
		}
		if err := q.InsertMcpAttachment(ctx, store.InsertMcpAttachmentParams{ID: ids.New().String(), SurfaceKey: key,
			ServerKey: a.Server, Position: int32(i), NarrowProject: a.NarrowProject, NarrowRepository: a.NarrowRepository,
			NarrowWorkspace: a.NarrowWorkspace, ReadOnly: a.ReadOnly, AllowedTools: tools}); err != nil {
			return Configuration{}, err
		}
	}
	if err := q.DeleteSurfaceExternalAttachments(ctx, key); err != nil {
		return Configuration{}, err
	}
	for i, e := range wanted.ExternalMcpServers {
		if err := q.InsertExternalAttachment(ctx, store.InsertExternalAttachmentParams{ID: ids.New().String(), SurfaceKey: key,
			CatalogKey: e.Key, Position: int32(i)}); err != nil {
			return Configuration{}, err
		}
	}
	saved, err := s.surface(ctx, q, key)
	if err != nil {
		return Configuration{}, err
	}
	snapshot, err := ojson.Marshal(saved)
	if err != nil {
		return Configuration{}, err
	}
	err = q.InsertSurfaceRevision(ctx, store.InsertSurfaceRevisionParams{ID: ids.New().String(), SurfaceKey: key,
		ChangedBy: by, ChangedAt: now, Snapshot: string(snapshot)})
	return saved, err
}

// SeedIfAbsent writes the shipped default of a surface the store holds no
// row for, unattributed; true when it wrote one. It never overwrites.
func (s Service) SeedIfAbsent(ctx context.Context, key string) (bool, error) {
	key, err := requireSurfaceKey(key)
	if err != nil {
		return false, err
	}
	wrote := false
	err = s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.GetSurfaceConfiguration(ctx, key); !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		wrote = true
		_, err := s.save(ctx, q, key, agentdefaults.Shipped(key), nil)
		return err
	})
	return wrote && err == nil, err
}

// ReplaceSystemPromptIfUnedited rewrites a stored system prompt to
// replacement where it is exactly expected, every other field kept, as an
// unattributed write; true when it did.
func (s Service) ReplaceSystemPromptIfUnedited(ctx context.Context, key, expected, replacement string) (bool, error) {
	return s.replaceIfUnedited(ctx, key, expected, replacement,
		func(r store.AgentSurfaceConfiguration) string { return r.SystemPrompt }, func(c *Configuration) *string { return &c.SystemPrompt })
}

// ReplaceInitialPromptIfUnedited is ReplaceSystemPromptIfUnedited for the
// surface's first prompt.
func (s Service) ReplaceInitialPromptIfUnedited(ctx context.Context, key, expected, replacement string) (bool, error) {
	return s.replaceIfUnedited(ctx, key, expected, replacement,
		func(r store.AgentSurfaceConfiguration) string { return r.InitialPrompt }, func(c *Configuration) *string { return &c.InitialPrompt })
}

// replaceIfUnedited rewrites the prompt that stored reads of the row and prompt
// names in the configuration.
func (s Service) replaceIfUnedited(ctx context.Context, key, expected, replacement string,
	stored func(store.AgentSurfaceConfiguration) string, prompt func(*Configuration) *string) (bool, error) {
	key, err := requireSurfaceKey(key)
	if err != nil {
		return false, err
	}
	wrote := false
	err = s.inTx(ctx, func(q *store.Queries) error {
		row, err := q.GetSurfaceConfiguration(ctx, key)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || stored(row) != expected {
			return err
		}
		current, err := s.surface(ctx, q, key)
		if err != nil {
			return err
		}
		*prompt(&current) = replacement
		wrote = true
		_, err = s.save(ctx, q, key, current, nil)
		return err
	})
	return wrote && err == nil, err
}

// AttachmentRequest is one built-in server as the editor sets it.
type AttachmentRequest = apigen.McpAttachmentRequest

// SurfaceRequest is the editor's whole configuration of a surface (Java
// SurfaceUpdateRequest). It carries no tool lists.
type SurfaceRequest = apigen.SurfaceUpdateRequest

// parseEnum is v trimmed when it is one of known, as Java's Enum.valueOf.
func parseEnum(v *string, known []string) (string, bool) {
	if wording.Blank(v) {
		return "", false
	}
	t := wording.Trim(*v)
	return t, slices.Contains(known, t)
}

// Validated is the request as a configuration, refusing what no launch can
// carry: an unknown harness or permission mode, a built-in server that does
// not exist, a catalog entry that does not exist, and a server attached
// twice (Java validated).
func (s Service) Validated(ctx context.Context, key string, r SurfaceRequest) (Configuration, error) {
	harness, ok := parseEnum(r.Harness, agentdefaults.Harnesses())
	if !ok {
		return Configuration{}, badRequest("Unknown harness: " + orNull(r.Harness) + " (known: CLAUDE, AGY)")
	}
	mode, ok := parseEnum(r.PermissionMode, agentdefaults.PermissionModes())
	if !ok {
		return Configuration{}, badRequest("Unknown permission mode: " + orNull(r.PermissionMode) + " (known: SKIP_PERMISSIONS, PROMPT)")
	}
	builtIn := agentdefaults.BuiltInServers()
	var seen []string
	servers := make([]agentdefaults.Attachment, 0, len(r.McpServers))
	for _, a := range r.McpServers {
		if a.Server == nil || !slices.Contains(builtIn, *a.Server) {
			return Configuration{}, badRequest("Unknown MCP server: " + orNull(a.Server) + " (known: " + strings.Join(builtIn, ", ") + ")")
		}
		if slices.Contains(seen, *a.Server) {
			return Configuration{}, badRequest("MCP server attached twice: " + *a.Server)
		}
		seen = append(seen, *a.Server)
		servers = append(servers, agentdefaults.Attachment{Server: *a.Server, NarrowProject: enum.Or(a.NarrowProject),
			NarrowRepository: enum.Or(a.NarrowRepository), NarrowWorkspace: enum.Or(a.NarrowWorkspace), ReadOnly: enum.Or(a.ReadOnly), AllowedTools: []string{}})
	}
	q := s.q()
	known, err := s.knownKeys(ctx, q)
	if err != nil {
		return Configuration{}, err
	}
	external := make([]agentdefaults.CatalogEntry, 0, len(r.ExternalMcpServers))
	for _, candidate := range r.ExternalMcpServers {
		key := wording.Trim(candidate)
		if !slices.Contains(known, key) {
			msg := "No MCP catalog entry `" + key + "`"
			if len(known) == 0 {
				msg += ". The catalog is empty — define the server first."
			} else {
				msg += " (defined: " + strings.Join(known, ", ") + ")"
			}
			return Configuration{}, badRequest(msg)
		}
		if slices.Contains(seen, key) {
			return Configuration{}, badRequest("MCP server attached twice: " + key)
		}
		seen = append(seen, key)
		entry, err := s.entry(ctx, q, key)
		if err != nil {
			return Configuration{}, err
		}
		external = append(external, entry)
	}
	disabled := make([]string, 0, len(r.DisabledPlugins))
	for _, candidate := range r.DisabledPlugins {
		if wording.Strip(candidate) == "" {
			return Configuration{}, badRequest("Disabled plugin must not be blank")
		}
		plugin := wording.Trim(candidate)
		if !slices.Contains(disabled, plugin) {
			disabled = append(disabled, plugin)
		}
	}
	slices.Sort(disabled)
	key, err = requireSurfaceKey(key)
	if err != nil {
		return Configuration{}, err
	}
	return Configuration{Surface: key, Harness: enum.Of(apigen.ParseAgentHarness, harness), Model: r.Model, Effort: r.Effort,
		RemoteControl: enum.Or(r.RemoteControl), PermissionMode: enum.Of(apigen.ParseAgentPermissionMode, mode), ActivityTracking: enum.Or(r.ActivityTracking),
		SystemPrompt: r.SystemPrompt, InitialPrompt: r.InitialPrompt, McpServers: servers,
		ExternalMcpServers: external, DisabledPlugins: disabled,
		Shipped: false}, nil
}
