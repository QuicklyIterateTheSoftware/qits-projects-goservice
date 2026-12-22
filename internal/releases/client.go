// Package releases calls qits-release-service for the phase advance and
// ticket completion flows (app.ReleaseRequests, qits-3397), and for the
// desk triggers' read of a release request (qits-4031).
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
	"slices"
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
	// The branches are read before anything is asked for: a repository whose
	// branches cannot be read is not one without them, and "nothing to release"
	// would close the ticket (qits-4626).
	held := map[string]map[string]bool{}
	read := func(repoID string) error {
		if _, ok := held[repoID]; ok || c.Githost == nil {
			return nil
		}
		var branches []githost.Branch
		err := githost.Insist(ctx, func() (err error) { branches, err = c.Githost.ListBranches(ctx, repoID); return err })
		if err != nil && !errors.Is(err, githost.ErrNotFound) {
			return err
		}
		held[repoID] = map[string]bool{}
		for _, b := range branches {
			held[repoID][b.Name] = true
			if repoID == item.WrapperRepositoryID && item.WrapperBranch != "" &&
				(b.Name == item.WrapperBranch || strings.HasPrefix(b.Name, item.WrapperBranch+"-")) {
				add(repoID, b.Name)
			}
		}
		return nil
	}
	repos := []string{}
	if item.WrapperRepositoryID != "" && item.WrapperBranch != "" {
		repos = append(repos, item.WrapperRepositoryID)
	}
	for _, t := range append(slices.Clone(nonWrapper), wrapper...) {
		repos = append(repos, t.repoID)
	}
	for _, repoID := range repos {
		if err := read(repoID); err != nil {
			return app.Released{Sentence: fmt.Sprintf("The branches of repository `%s` could not be read from the git host, so no"+
				" release was asked for. Ask for it with a release request. (%v)", repoID, err)}, nil
		}
	}
	ordered := append(nonWrapper, wrapper...)
	exists := func(repoID, branch string) bool { return c.Githost == nil || held[repoID][branch] }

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
// ended (Java TicketWrapperDone.settled and reconciled). The wrapper's
// ledger row decides when there is one: LIVE is FINALIZED, WITHDRAWN with
// its request withdrawn as the empty wrapper is EMPTY, and every other row
// has not ended — the git host's DELETED_MERGED proof is not made here, and
// NO_BRANCH is for a branch with no row at all, as in Java. With no row, the
// repository's requests naming branch and the githost's branches decide.
func (c *Client) WrapperEnded(ctx context.Context, projectID, wrapperRepositoryID, branch string) (app.WrapperEnding, error) {
	held, err := c.ledgerRow(ctx, projectID, wrapperRepositoryID, branch)
	if err != nil {
		return app.WrapperEnding{}, err
	}
	if held != nil {
		row := held.wrapperRow()
		// Only a WITHDRAWN row needs its request: the empty wrapper's proof.
		if row.Step == "WITHDRAWN" && row.RequestID != nil {
			if row.Request, err = c.wrapperRequest(ctx, projectID, *row.RequestID); err != nil {
				return app.WrapperEnding{}, err
			}
		}
		ended, _ := row.Ended()
		return ended, nil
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
			if withdrawnEmpty(r.Detail) {
				return app.WrapperEnding{Ending: "EMPTY", QualifiedID: r.QualifiedID}, nil
			}
		case "DECLINED", "OBSOLETE", "SUPERSEDED":
		default:
			return app.WrapperEnding{}, nil
		}
	}
	if c.Githost != nil {
		// A ticket is closed on NO_BRANCH: only the githost's own word is one.
		branches, err := c.Githost.ListBranches(ctx, wrapperRepositoryID)
		if err != nil && !errors.Is(err, githost.ErrNotFound) {
			return app.WrapperEnding{}, err
		}
		if !slices.ContainsFunc(branches, func(b githost.Branch) bool { return b.Name == branch }) {
			return app.WrapperEnding{Ending: "NO_BRANCH"}, nil
		}
	}
	return app.WrapperEnding{}, nil
}

// WrapperRow is the wrapper repository's ledger row for branch and the
// request it names, read off qits-release; nil when there is no row. A
// request qits-release no longer knows leaves Request nil.
func (c *Client) WrapperRow(ctx context.Context, projectID, wrapperRepositoryID, branch string) (*app.WrapperRow, error) {
	held, err := c.ledgerRow(ctx, projectID, wrapperRepositoryID, branch)
	if err != nil || held == nil {
		return nil, err
	}
	row := held.wrapperRow()
	if row.RequestID != nil {
		if row.Request, err = c.wrapperRequest(ctx, projectID, *row.RequestID); err != nil {
			return nil, err
		}
	}
	return &row, nil
}

// deliveryRow is one row of qits-release's branch deliveries
// (BranchDeliveryRow there).
type deliveryRow struct {
	RepoID      string  `json:"repoId"`
	Step        string  `json:"step"`
	RequestID   *string `json:"requestId"`
	QualifiedID *string `json:"qualifiedId"`
	Version     *string `json:"version"`
}

func (d deliveryRow) wrapperRow() app.WrapperRow {
	return app.WrapperRow{Step: d.Step, RequestID: d.RequestID, QualifiedID: d.QualifiedID, Version: d.Version}
}

// ledgerRow is the delivery ledger's row of branch in the repository
// repositoryID of the project projectID; nil when there is none. Any answer
// but a 200 is an error.
func (c *Client) ledgerRow(ctx context.Context, projectID, repositoryID, branch string) (*deliveryRow, error) {
	q := url.Values{"branch": {branch}, "repository": {repositoryID}}
	if projectID != "" {
		q.Set("project", projectID)
	}
	status, body, err := c.do(ctx, http.MethodGet, "/release/api/branch-deliveries?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Deliveries []deliveryRow `json:"deliveries"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: branch deliveries that are no JSON: %w", err)
	}
	// repository= matches a repository's id or its name: the id decides.
	for _, d := range answer.Deliveries {
		if d.RepoID == repositoryID {
			return &d, nil
		}
	}
	return nil, nil
}

// wrapperRequest is the project's release request id; nil when qits-release
// knows none.
func (c *Client) wrapperRequest(ctx context.Context, projectID, id string) (*app.WrapperRequest, error) {
	r, err := c.projectRequest(ctx, projectID, id)
	if err != nil || r == nil {
		return nil, err
	}
	return &app.WrapperRequest{ID: r.ID, QualifiedID: r.QualifiedID, State: r.State, ApprovalState: r.ApprovalState,
		WithdrawnEmpty: r.State == "WITHDRAWN" && withdrawnEmpty(r.Detail)}, nil
}

// RequestState is the project's release request ref names, its id or its
// qualified id, as qits-release reads it now; nil when it knows none.
func (c *Client) RequestState(ctx context.Context, projectID, ref string) (*app.RequestState, error) {
	r, err := c.projectRequest(ctx, projectID, ref)
	if err != nil || r == nil {
		return nil, err
	}
	out := &app.RequestState{ID: r.ID, QualifiedID: r.QualifiedID, State: r.State, MergedSha: r.MergedSha}
	for _, req := range r.ApprovalRequirements {
		out.Requirements = append(out.Requirements, app.RequirementState{ID: req.ID, Satisfied: req.Satisfied})
	}
	return out, nil
}

// projectRequest is the part of qits-release's ReleaseRequestDto read here.
type projectRequest struct {
	ID                   string `json:"id"`
	QualifiedID          string `json:"qualifiedId"`
	State                string `json:"state"`
	ApprovalState        string `json:"approvalState"`
	Detail               string `json:"detail"`
	MergedSha            string `json:"mergedSha"`
	ApprovalRequirements []struct {
		ID        string `json:"id"`
		Satisfied bool   `json:"satisfied"`
	} `json:"approvalRequirements"`
}

// noSuchReleaseRequest is the code of qits-release's 404 for a request it does
// not know (qits-4385).
const noSuchReleaseRequest = "NO_SUCH_RELEASE_REQUEST"

// unknownRequest tells whether the answer is the 404 that names the request
// ref of projectID as unknown: by its code, or, when it has none (a
// qits-release before qits-4385), by its exact sentence. The desk's lines about
// the request are dropped on it, so any other 404 is a failure (qits-4626).
func unknownRequest(status int, body []byte, projectID, ref string) bool {
	var answer struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	return status == http.StatusNotFound && json.Unmarshal(body, &answer) == nil && (answer.Code == noSuchReleaseRequest ||
		answer.Code == "" && answer.Message == "No release request "+ref+" in project "+projectID+".")
}

// projectRequest is the project's release request ref names
// (ProjectReleaseRequest there); nil when qits-release knows none.
func (c *Client) projectRequest(ctx context.Context, projectID, ref string) (*projectRequest, error) {
	path := "/release/api/projects/" + url.PathEscape(projectID) + "/release-requests/" + url.PathEscape(ref)
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if unknownRequest(status, body, projectID, ref) {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, answered(status, body)
	}
	var answer struct {
		Request projectRequest `json:"request"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("release: a release request that is no JSON: %w", err)
	}
	return &answer.Request, nil
}

// javaEmptyWrapperWithdrawn is the detail Java's ReleaseRequests wrote on a
// wrapper request it withdrew because its fold added nothing to main
// (EMPTY_WRAPPER_WITHDRAWN); requests carried over from it still say so.
const javaEmptyWrapperWithdrawn = "Withdrawn: the fold adds nothing to main and the estate pins are fresh"

// withdrawnEmpty is whether a WITHDRAWN request's detail says it was
// withdrawn as the empty wrapper.
func withdrawnEmpty(detail string) bool {
	lower := strings.ToLower(detail)
	return detail == javaEmptyWrapperWithdrawn || strings.Contains(lower, "empty") || strings.Contains(lower, "no changes")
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
