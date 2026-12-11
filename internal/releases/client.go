// Package releases calls qits-release-service for the phase advance and
// ticket completion flows (app.ReleaseRequests, qits-3397).
package releases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

// BranchLister checks whether a branch exists on the githost.
type BranchLister interface {
	ListBranches(ctx context.Context, repoID string) ([]githost.Branch, error)
}

// Client implements app.ReleaseRequests against qits-release-service.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Githost BranchLister
}

// New returns a client for qits-release-service at base.
func New(base string, tokens httpx.TokenSource, gh BranchLister) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{
		BaseURL: base,
		HTTP:    &http.Client{Transport: t, Timeout: 60 * time.Second},
		Githost: gh,
	}
}

type requestSummary struct {
	ID          string `json:"id"`
	QualifiedID string `json:"qualifiedId"`
	State       string `json:"state"`
	Version     string `json:"version"`
	Detail      string `json:"detail"`
	Sources     []struct {
		Name string `json:"name"`
	} `json:"sources"`
}

// OpenCarrying returns the qualified id of the open release request on
// repositoryID naming branch as a source, or "" when none does.
func (c *Client) OpenCarrying(ctx context.Context, repositoryID, branch string) (string, error) {
	reqs, err := c.listRepositoryRequests(ctx, repositoryID, "")
	if err != nil {
		return "", err
	}
	for _, r := range reqs {
		if r.State == "FINALIZED" || r.State == "WITHDRAWN" || r.State == "DECLINED" || r.State == "OBSOLETE" || r.State == "SUPERSEDED" {
			continue
		}
		for _, s := range r.Sources {
			if s.Name == branch {
				return r.QualifiedID, nil
			}
		}
	}
	return "", nil
}

// ReleaseVerified asks qits-release-service to release each existing branch
// of a VERIFIED item, non-wrapper repositories first and the wrapper last.
func (c *Client) ReleaseVerified(ctx context.Context, item app.VerifiedItem) (app.Released, error) {
	type target struct {
		repoID string
		branch string
	}
	var nonWrapper, wrapper []target
	seen := map[target]bool{}
	add := func(repoID, branch string) {
		if repoID == "" || branch == "" {
			return
		}
		t := target{repoID: repoID, branch: branch}
		if seen[t] {
			return
		}
		seen[t] = true
		if repoID == item.WrapperRepositoryID {
			wrapper = append(wrapper, t)
		} else {
			nonWrapper = append(nonWrapper, t)
		}
	}
	for _, b := range item.Branches {
		add(b.RepositoryID, b.Branch)
	}
	if item.WrapperRepositoryID != "" && item.WrapperBranch != "" && c.Githost != nil {
		if branches, err := c.Githost.ListBranches(ctx, item.WrapperRepositoryID); err == nil {
			prefix := item.WrapperBranch + "-"
			for _, b := range branches {
				if b.Name == item.WrapperBranch || strings.HasPrefix(b.Name, prefix) {
					add(item.WrapperRepositoryID, b.Name)
				}
			}
		}
	}
	ordered := append(nonWrapper, wrapper...)

	branchCache := map[string]map[string]bool{}
	exists := func(repoID, branch string) bool {
		if c.Githost == nil {
			return true
		}
		set, ok := branchCache[repoID]
		if !ok {
			set = map[string]bool{}
			if branches, err := c.Githost.ListBranches(ctx, repoID); err == nil {
				for _, b := range branches {
					set[b.Name] = true
				}
			}
			branchCache[repoID] = set
		}
		return set[branch]
	}

	var opened []string
	var notes []string
	anyActive := false
	for _, t := range ordered {
		if !exists(t.repoID, t.branch) {
			continue
		}
		qid, note, active, err := c.openOrJoin(ctx, t.repoID, t.branch)
		if err != nil {
			notes = append(notes, fmt.Sprintf("`%s`: %v", t.branch, err))
			continue
		}
		if active {
			anyActive = true
		}
		if qid != "" {
			opened = append(opened, fmt.Sprintf("`%s` (`%s`)", qid, t.branch))
		} else if note != "" {
			notes = append(notes, fmt.Sprintf("`%s`: %s", t.branch, note))
		}
	}

	var parts []string
	if len(opened) > 0 {
		parts = append(parts, "Asked qits-release to release "+strings.Join(opened, ", ")+".")
	}
	if len(notes) > 0 {
		parts = append(parts, strings.Join(notes, "; ")+".")
	}
	if len(item.OutOfScope) > 0 {
		parts = append(parts, "Branches outside this item's scope were not released: "+strings.Join(item.OutOfScope, ", ")+".")
	}
	if !anyActive && len(parts) == 0 {
		parts = append(parts, "Nothing was left to release for this "+strings.ToLower(item.Archetype)+".")
	}
	return app.Released{
		Sentence:         strings.Join(parts, " "),
		NothingToRelease: !anyActive,
	}, nil
}

// WrapperEnded checks whether the wrapper release request carrying branch has
// ended, combining qits-release's branch deliveries, repository requests, and
// githost branch presence.
func (c *Client) WrapperEnded(ctx context.Context, _, wrapperRepositoryID, branch string) (app.WrapperEnding, error) {
	q := url.Values{"repositoryId": {wrapperRepositoryID}, "branch": {branch}}
	status, body, err := c.do(ctx, http.MethodGet, "/release/api/branch-deliveries?"+q.Encode(), nil)
	if err != nil {
		return app.WrapperEnding{}, err
	}
	if status == http.StatusOK {
		var answer struct {
			Deliveries []struct {
				State                     string `json:"state"`
				Version                   string `json:"version"`
				ReleaseRequestQualifiedID string `json:"releaseRequestQualifiedId"`
			} `json:"deliveries"`
		}
		if err := json.Unmarshal(body, &answer); err == nil {
			for _, d := range answer.Deliveries {
				switch d.State {
				case "LIVE":
					return app.WrapperEnding{
						Ending:      "FINALIZED",
						QualifiedID: d.ReleaseRequestQualifiedID,
						Version:     d.Version,
					}, nil
				case "JOINED", "RELEASING":
					return app.WrapperEnding{}, nil
				}
			}
		}
	}
	reqs, err := c.listRepositoryRequests(ctx, wrapperRepositoryID, "all")
	if err != nil {
		return app.WrapperEnding{}, err
	}
	for _, r := range reqs {
		matched := false
		for _, s := range r.Sources {
			if s.Name == branch {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		switch r.State {
		case "FINALIZED":
			return app.WrapperEnding{Ending: "FINALIZED", QualifiedID: r.QualifiedID, Version: r.Version}, nil
		case "WITHDRAWN":
			if strings.Contains(strings.ToLower(r.Detail), "empty") || strings.Contains(strings.ToLower(r.Detail), "no changes") {
				return app.WrapperEnding{Ending: "EMPTY", QualifiedID: r.QualifiedID}, nil
			}
		case "DECLINED", "OBSOLETE", "SUPERSEDED":
		default:
			return app.WrapperEnding{}, nil
		}
	}
	if c.Githost != nil {
		branches, err := c.Githost.ListBranches(ctx, wrapperRepositoryID)
		if err == nil {
			for _, b := range branches {
				if b.Name == branch {
					return app.WrapperEnding{}, nil
				}
			}
			return app.WrapperEnding{Ending: "NO_BRANCH"}, nil
		} else if errors.Is(err, githost.ErrNotFound) {
			return app.WrapperEnding{Ending: "NO_BRANCH"}, nil
		}
	}
	return app.WrapperEnding{}, nil
}

func (c *Client) openOrJoin(ctx context.Context, repoID, branch string) (qid, note string, active bool, err error) {
	raw, err := json.Marshal(map[string]string{"branch": branch, "priority": "MEDIUM"})
	if err != nil {
		return "", "", false, err
	}
	status, body, err := c.do(ctx, http.MethodPost, "/release/api/repositories/"+url.PathEscape(repoID)+"/release-requests", raw)
	if err != nil {
		return "", "", false, err
	}
	if status == http.StatusCreated || status == http.StatusOK {
		var answer struct {
			Request requestSummary `json:"request"`
		}
		if err := json.Unmarshal(body, &answer); err != nil {
			return "", "", true, fmt.Errorf("release answered non-JSON: %w", err)
		}
		return answer.Request.QualifiedID, "", true, nil
	}
	if status == http.StatusConflict || status == http.StatusBadRequest {
		var problem struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &problem)
		msg := strings.TrimSpace(problem.Message)
		if open, oerr := c.OpenCarrying(ctx, repoID, branch); oerr == nil && open != "" {
			return open, "", true, nil
		}
		if msg == "" {
			msg = fmt.Sprintf("refused (%d)", status)
		}
		return "", msg, false, nil
	}
	return "", "", false, answered(status, body)
}

func (c *Client) listRepositoryRequests(ctx context.Context, repoID, state string) ([]requestSummary, error) {
	path := "/release/api/repositories/" + url.PathEscape(repoID) + "/release-requests"
	if state != "" {
		path += "?state=" + url.QueryEscape(state)
	}
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Requests []requestSummary `json:"requests"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a request list that is no JSON: %w", err)
	}
	return answer.Requests, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("release: %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("release: %s %s: %w", method, path, err)
	}
	return res.StatusCode, raw, nil
}

func answered(status int, body []byte) error {
	text := strings.TrimSpace(string(body))
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return fmt.Errorf("release answered %d: %s", status, text)
}
