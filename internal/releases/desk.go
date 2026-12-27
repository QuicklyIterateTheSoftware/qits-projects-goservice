package releases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// What the delivery desk is told of the release requests when it starts with
// an empty conversation (qits-5515).

// heldDeploy is the deploy hold on qits-release's ReleaseRequestDto.
type heldDeploy struct {
	Held      bool       `json:"deployHold"`
	By        string     `json:"deployHoldBy"`
	ByAgentID string     `json:"deployHoldByAgentId"`
	At        *time.Time `json:"deployHoldAt"`
	Reason    string     `json:"deployHoldReason"`
}

// hold is nil when the deploy is not held: the other fields then name who
// lifted the hold.
func (h heldDeploy) hold() *app.DeployHold {
	if !h.Held {
		return nil
	}
	return &app.DeployHold{By: h.By, ByAgentID: h.ByAgentID, At: h.At, Reason: h.Reason}
}

// OpenRequests are the open release requests of the project, by its slug, in
// every repository. Without a state qits-release answers all open ones and the
// last ended ones, which are left out here.
func (c *Client) OpenRequests(ctx context.Context, project string) ([]app.OpenRequest, error) {
	status, body, err := c.do(ctx, http.MethodGet, "/release/api/projects/"+url.PathEscape(project)+"/release-requests", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Requests *[]struct {
			QualifiedID   string `json:"qualifiedId"`
			State         string `json:"state"`
			RepoName      string `json:"repoName"`
			Detail        string `json:"detail"`
			ApprovalState string `json:"approvalState"`
			heldDeploy
		} `json:"requests"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a project's release requests that are unreadable: %w", err)
	}
	if answer.Requests == nil {
		return nil, errors.New("release: an answer without the project's release requests")
	}
	out := []app.OpenRequest{}
	for _, r := range *answer.Requests {
		if r.QualifiedID == "" || r.State == "" {
			return nil, errors.New("release: a release request of the project names no id or no state")
		}
		if !endedState(r.State) {
			out = append(out, app.OpenRequest{QualifiedID: r.QualifiedID, State: r.State, Repository: r.RepoName,
				Detail: r.Detail, ApprovalState: r.ApprovalState, Hold: r.hold()})
		}
	}
	return out, nil
}

// RequestComments are the comments of the review threads of the release
// request ref names, its id or its qualified id, of any project: thread by
// thread, each in the order it was written. qits-release marks them read for
// this service only.
func (c *Client) RequestComments(ctx context.Context, ref string) ([]app.RequestComment, error) {
	path := "/release/api/repositories/" + anyRepository + "/release-requests/" + url.PathEscape(ref) + "/threads?includeRead=true"
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Threads *[]struct {
			ID       string `json:"id"`
			Resolved bool   `json:"resolved"`
			Comments *[]struct {
				ID            string    `json:"id"`
				Author        string    `json:"author"`
				AuthorAgentID string    `json:"authorAgentId"`
				Body          string    `json:"body"`
				CreatedAt     time.Time `json:"createdAt"`
			} `json:"comments"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: review threads that are unreadable: %w", err)
	}
	if answer.Threads == nil {
		return nil, fmt.Errorf("release: an answer without the review threads of %s", ref)
	}
	out := []app.RequestComment{}
	for _, t := range *answer.Threads {
		if t.ID == "" || t.Comments == nil {
			return nil, fmt.Errorf("release: a review thread of %s without its id or its comments", ref)
		}
		for _, m := range *t.Comments {
			if m.ID == "" || m.CreatedAt.IsZero() {
				return nil, fmt.Errorf("release: a review comment of %s without its id or its time", ref)
			}
			out = append(out, app.RequestComment{ThreadID: t.ID, Resolved: t.Resolved, ID: m.ID, Author: m.Author,
				AuthorAgentID: m.AuthorAgentID, Body: m.Body, CreatedAt: m.CreatedAt})
		}
	}
	return out, nil
}
