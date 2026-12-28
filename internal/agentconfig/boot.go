package agentconfig

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Boot brings the store up to what ships, as Java does at every start
// (AgentSurfaceSeed, AgentBriefRollout, DeliveryDeskBriefRollout,
// DevelopmentGuideSeed): it writes each shipped surface and guide part the
// store lacks, then rewrites each stored prompt that still holds an earlier
// shipped text to the current one, in its form for the queue as it is set
// (qits-5423). An edited prompt stays. Boot never
// fails: what it cannot write still reads as its shipped default, and the
// next start tries again.
func (s Service) Boot(ctx context.Context) {
	seeded := s.SeedSurfaces(ctx)
	rolled := s.roll(ctx, append(agentdefaults.BriefRollouts(), agentdefaults.DeliveryDeskRollout()), s.ReplaceSystemPromptIfUnedited)
	rolled += s.roll(ctx, agentdefaults.InitialPromptRollouts(), s.ReplaceInitialPromptIfUnedited)
	guide := 0
	for _, k := range agentdefaults.GuideKeys() {
		guide += s.seed(ctx, k)
	}
	rolled += s.roll(ctx, agentdefaults.GuideRollouts(), s.ReplaceSystemPromptIfUnedited)
	rolled += s.FollowQueue(ctx)
	s.log().Info("agent configuration is up to date with what ships", "surfaces_seeded", seeded, "guide_parts_seeded", guide,
		"prompts_rolled_forward", rolled)
}

// QueueOn says whether the queue gives out the work (qits-5422). Everything that
// a text or the desk is told depends on asks here.
func (s Service) QueueOn(ctx context.Context) (bool, error) {
	set, err := store.New(s.D.DB).GetQueueSetting(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // off is the default
	}
	return err == nil && set.Mode == apigen.WorkQueueModeOn.String(), err
}

// FollowQueue gives each unedited text that depends on the queue its form for the
// queue as it is set now (qits-5423); the number rewritten. Call it after each
// change of the setting. While the setting cannot be read, the texts stay.
func (s Service) FollowQueue(ctx context.Context) int {
	on, err := s.QueueOn(ctx)
	if err != nil {
		s.log().Warn("the texts stay as they are: the queue's setting could not be read", "error", err)
		return 0
	}
	return s.roll(ctx, agentdefaults.QueueRollouts(on), s.ReplaceSystemPromptIfUnedited)
}

// SeedSurfaces writes each shipped surface the store holds no row for;
// the number written.
func (s Service) SeedSurfaces(ctx context.Context) int {
	n := 0
	for _, k := range agentdefaults.Surfaces() {
		n += s.seed(ctx, k)
	}
	return n
}

func (s Service) seed(ctx context.Context, key string) int {
	wrote, err := s.SeedIfAbsent(ctx, key)
	if err != nil {
		s.log().Warn("could not seed an agent surface; it reads as its shipped default and the next start tries again",
			"surface", key, "error", err)
	}
	if wrote {
		return 1
	}
	return 0
}

// roll rewrites, with replace, each surface still holding one of its previous
// texts; the number rewritten.
func (s Service) roll(ctx context.Context, rollouts []agentdefaults.Rollout,
	replace func(ctx context.Context, key, expected, replacement string) (bool, error)) int {
	n := 0
	for _, r := range rollouts {
		for _, previous := range r.Previous {
			wrote, err := replace(ctx, r.Surface, previous, r.Current)
			if err != nil {
				s.log().Warn("could not roll a shipped prompt forward; the next start tries again", "surface", r.Surface, "error", err)
				break
			}
			if wrote {
				n++
				break
			}
		}
	}
	return n
}
