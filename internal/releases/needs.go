package releases

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

// What a work item's needs ask of the release requests and the branches of any
// project (qits-5194).

// anyRepository stands, in a path, for the repository of the request that is
// named: a request's id is one of the whole platform.
const anyRepository = "-"

// NeededRequest is the release request ref names, its id or its qualified id,
// of any project; nil when qits-release knows none.
func (c *Client) NeededRequest(ctx context.Context, ref string) (*app.NeededRequest, error) {
	path := "/release/api/repositories/" + anyRepository + "/release-requests/" + url.PathEscape(ref)
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if missingRequest(status, body) {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Request struct {
			QualifiedID  string          `json:"qualifiedId"`
			ProjectSlug  string          `json:"projectSlug"`
			State        string          `json:"state"`
			Detail       string          `json:"detail"`
			SupersededBy string          `json:"supersededByQualifiedId"`
			Sources      []requestSource `json:"sources"`
			heldDeploy
		} `json:"request"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a release request that is no JSON: %w", err)
	}
	r := answer.Request
	if r.QualifiedID == "" || r.State == "" {
		return nil, fmt.Errorf("release: the answer for %s names no request or no state", ref)
	}
	out := &app.NeededRequest{QualifiedID: r.QualifiedID, ProjectSlug: r.ProjectSlug, State: r.State, Detail: r.Detail, SupersededBy: r.SupersededBy,
		Hold: r.hold()}
	for _, s := range r.Sources {
		out.Branches = append(out.Branches, s.Name)
	}
	return out, nil
}

// missingRequest tells whether the answer is qits-release's 404 for a request
// it does not know. Any other 404 (a proxy, a wrong path) is a failure: a need
// must not end on it.
func missingRequest(status int, body []byte) bool {
	var answer struct {
		Code string `json:"code"`
	}
	return status == http.StatusNotFound && json.Unmarshal(body, &answer) == nil && answer.Code == noSuchReleaseRequest
}

// NeededBranch is where branch stands in the project's repository of this name;
// its Step is "" while no release request carried it.
func (c *Client) NeededBranch(ctx context.Context, b app.NeededBranch) (app.BranchStanding, error) {
	rows, err := c.deliveries(ctx, b.ProjectID, "", b.Branch)
	if err != nil {
		return app.BranchStanding{}, err
	}
	found := deliveryOf(rows, b.Repository)
	if found == nil {
		return app.BranchStanding{}, nil
	}
	row := *found
	out := app.BranchStanding{Step: row.Step}
	if row.QualifiedID != nil {
		out.Request = *row.QualifiedID
	}
	if !canBeDropped(row) || c.Githost == nil {
		return out, nil
	}
	branches, err := c.Githost.ListBranches(ctx, b.ProjectSlug, b.Repository)
	if err != nil {
		return app.BranchStanding{}, err
	}
	out.Dropped = !slices.ContainsFunc(branches, func(at githost.Branch) bool { return at.Name == b.Branch })
	return out, nil
}

// canBeDropped tells whether a branch at this step ends unreleased when it is
// deleted. One that is in a running request is qits-release's to judge: it says
// FAILED when the fold misses it. One that has a version is released already.
func canBeDropped(d deliveryRow) bool {
	switch d.Step {
	case "PUSHED", "FAILED", "CONFLICTED":
		return d.Version == nil || strings.TrimSpace(*d.Version) == ""
	}
	return false
}
