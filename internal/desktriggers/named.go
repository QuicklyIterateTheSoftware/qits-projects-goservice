package desktriggers

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// itemNamed is the work item an event of qits-workspaces is about. The
// qualified id counts; the technical id stands in for it in an event that
// lacks it, because it is older or the name could not be looked up. It goes
// with qits-4915.
type itemNamed struct {
	WorkQualifiedID string `json:"workQualifiedId"`
	WorkID          string `json:"workId"`
}

// named is the item's name; "" for an event about no work item.
func (i itemNamed) named() string {
	return cmp.Or(strings.TrimSpace(i.WorkQualifiedID), strings.TrimSpace(i.WorkID))
}

// find is the item; found is false when this service has none of that name.
func (i itemNamed) find(ctx context.Context, q *store.Queries) (e store.Entity, found bool, err error) {
	e, err = resolve.Entity(ctx, q, i.named())
	var he *app.HTTPError
	if errors.As(err, &he) {
		return e, false, nil
	}
	return e, err == nil, err
}

// projectNamed is the project an event of qits-workspaces is about: its slug,
// else what stands in projectId, as with itemNamed.
type projectNamed struct {
	ProjectSlug string `json:"projectSlug"`
	ProjectID   string `json:"projectId"`
}

func (p projectNamed) named() string {
	return cmp.Or(strings.TrimSpace(p.ProjectSlug), strings.TrimSpace(p.ProjectID))
}
