package projects

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// ConfigConsumer keys the wrapper-configuration listener's claims and
// watermark. It is storage: a new value is a new consumer.
const ConfigConsumer = "projects-goservice-wrapper-config"

// publishCommit is the part of the githost's SCMPublishCommit read here.
// ProjectID is the project's slug, or its id where the githost knows no slug.
type publishCommit struct {
	ProjectID string `json:"projectId"`
	RepoName  string `json:"repoName"`
	Branch    string `json:"branch"`
}

// Listener reads a project's project.yml again when its wrapper's main
// branch moves (qits-4993), and announces ProjectChanged when a value moved.
// It starts at the head of the log: the boot pass reads what came before.
func (s Service) Listener() eventstream.Listener {
	return eventstream.Listener{
		ConsumerID: ConfigConsumer,
		Names:      []string{"SCMPublishCommit"},
		Selects: func(f eventstream.Frame) bool {
			var ev publishCommit
			return f.Decode(&ev) == nil && wrapperSlug(ev.RepoName) != ""
		},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev publishCommit
			if err := f.Decode(&ev); err != nil {
				s.D.Log.Warn("an unreadable SCMPublishCommit is skipped", "event", f.ID, "error", err)
				return nil
			}
			return s.wrapperMoved(ctx, ev)
		},
	}
}

// wrapperSlug is the slug in a wrapper's name, <slug>-<slug>; empty for any
// other name.
func wrapperSlug(name string) string {
	half := len(name) / 2
	if len(name)%2 == 0 || name[half] != '-' || name[:half] != name[half+1:] {
		return ""
	}
	return name[:half]
}

// wrapperMoved re-asserts the configuration of the project whose wrapper's
// main branch moved. An error leaves the event owed.
func (s Service) wrapperMoved(ctx context.Context, ev publishCommit) error {
	p, err := store.New(s.D.DB).GetProjectBySlug(ctx, wrapperSlug(ev.RepoName))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if ev.ProjectID != p.Slug && ev.ProjectID != p.ID {
		return nil // another project's repository of that name
	}
	wrapper, ok, err := s.wrapper(ctx, p)
	if err != nil || !ok || ev.Branch != wrapper.Main() {
		return err
	}
	return s.assertConfig(ctx, p.ID, wrapper, false)
}
