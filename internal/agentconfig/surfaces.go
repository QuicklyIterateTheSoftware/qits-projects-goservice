package agentconfig

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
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

// QueueOn says whether the queue gives out the work (qits-5422). Everything that
// a text or the desk is told depends on asks here.
func (s Service) QueueOn(ctx context.Context) (bool, error) {
	set, err := s.q().GetQueueSetting(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // off is the default
	}
	return err == nil && set.Mode == apigen.WorkQueueModeOn.String(), err
}

// Surfaces are every code-defined surface in listing order, rendered for the
// current work queue mode and with any code-declared external MCP catalog
// entries resolved. Guide parts are no surfaces.
func (s Service) Surfaces(ctx context.Context) ([]Configuration, error) {
	queueOn, err := s.QueueOn(ctx)
	if err != nil {
		return nil, err
	}
	q := s.q()
	keys := agentdefaults.Surfaces()
	out := make([]Configuration, 0, len(keys))
	for _, k := range keys {
		c := agentdefaults.ShippedForQueue(k, queueOn)
		external, err := s.attachedTo(ctx, q, k)
		if err != nil {
			return nil, err
		}
		c.ExternalMcpServers = external
		out = append(out, c)
	}
	return out, nil
}

// legacySurfaceAliases maps retired surface keys to their canonical key on
// single-surface reads so older callers never break during rollout (qits-6153).
var legacySurfaceAliases = map[string]string{
	"project.ui-builder": agentdefaults.ProjectRefiner,
}

// Surface is one code-defined surface, resolved for the current work queue
// mode; an unknown key answers the neutral default, never a 404.
func (s Service) Surface(ctx context.Context, key string) (Configuration, error) {
	key, err := requireSurfaceKey(key)
	if err != nil {
		return Configuration{}, err
	}
	if canonical, ok := legacySurfaceAliases[key]; ok {
		key = canonical
	}
	queueOn, err := s.QueueOn(ctx)
	if err != nil {
		return Configuration{}, err
	}
	c := agentdefaults.ShippedForQueue(key, queueOn)
	external, err := s.attachedTo(ctx, s.q(), key)
	if err != nil {
		return Configuration{}, err
	}
	c.ExternalMcpServers = external
	return c, nil
}
