package githost

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The codes of the githost's answers about a branch, in the field error.
const (
	noSuchBranch = "no-such-branch"
	noSuchCommit = "no-such-commit"
	// RefMoved: the branch is at another commit than the one stated.
	RefMoved = "ref-moved"
)

// KeptRef is the ref under which the githost keeps the last commit of a branch
// that was given up. Agents cannot write it, and no branch list has it.
func KeptRef(branch, sha string) string { return "refs/qits/given-up/" + branch + "/" + sha }

// refForm is what the githost takes for a ref it is asked to look into.
var refForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,254}$`)

// CanKeep tells whether KeptOf can be asked about the branch at a commit of
// this form: a branch it cannot be asked about must not be given up, since
// nobody could tell that its commit was kept.
func CanKeep(branch, sha string) bool {
	return !strings.Contains(branch, "..") && refForm.MatchString(branch) && refForm.MatchString(KeptRef(branch, sha))
}

// branchPath is the operation of a branch. The slashes of its name stay.
func branchPath(branch string) string {
	return "/branches/" + strings.ReplaceAll(url.PathEscape(branch), "%2F", "/")
}

// BranchHead is the commit the branch of the project's repository stands at;
// ErrNotFound when the githost says that the repository has no such branch.
func (c *Client) BranchHead(ctx context.Context, slug, repository, branch string) (string, error) {
	at, err := repositoryPath(slug, repository, branchPath(branch), nil)
	if err != nil {
		return "", err
	}
	status, body, err := c.do(ctx, http.MethodGet, at, nil)
	switch {
	case err != nil:
		return "", err
	case missing(status, body, noSuchBranch):
		return "", ErrNotFound
	case status != http.StatusOK:
		return "", answered(status, body)
	}
	var head struct {
		Sha string `json:"sha"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return "", fmt.Errorf("githost: a branch that is no JSON: %w", err)
	}
	if head.Sha == "" {
		return "", fmt.Errorf("githost: the branch %s has no commit in the answer", branch)
	}
	return head.Sha, nil
}

// GiveUpBranch deletes the branch while it stands at sha, and has the githost
// keep that commit under KeptRef. ErrNotFound: there is no such branch, and
// the commit is not kept either. A *StatusError is its refusal, with its code:
// nothing is changed; after any other error nobody knows, and the same call may be
// repeated: it answers nil also when the first one did it.
//
// A githost from before qits-5025 deletes the branch and keeps nothing, and
// answers the same: ask Keeps.
func (c *Client) GiveUpBranch(ctx context.Context, slug, repository, branch, sha string) error {
	at, err := repositoryPath(slug, repository, branchPath(branch),
		url.Values{"expectedSha": {sha}, "keep": {"true"}, "projectId": {slug}, "repoName": {repository}})
	if err != nil {
		return err
	}
	status, body, err := c.do(ctx, http.MethodDelete, at, nil)
	switch {
	case err != nil:
		return err
	case status == http.StatusNoContent:
		return nil
	case missing(status, body, noSuchBranch):
		return ErrNotFound
	case status == http.StatusNotFound:
		return answered(status, body)
	}
	var refusal struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	if status >= 400 && status < 500 && json.Unmarshal(body, &refusal) == nil && refusal.Error != "" {
		return &StatusError{Status: status, Code: refusal.Error, Message: strings.TrimSpace(refusal.Error + " " + refusal.Detail)}
	}
	return answered(status, body)
}

// Keeps tells whether the githost keeps the commit of a branch that was given up.
func (c *Client) Keeps(ctx context.Context, slug, repository, branch, sha string) (bool, error) {
	return c.Contains(ctx, slug, repository, sha, KeptRef(branch, sha))
}

// Contains tells whether the commit is in the history of the ref in; false
// also when the repository has no such commit or no such ref.
func (c *Client) Contains(ctx context.Context, slug, repository, commit, in string) (bool, error) {
	at, err := repositoryPath(slug, repository, "/contains", url.Values{"commit": {commit}, "in": {in}})
	if err != nil {
		return false, err
	}
	status, body, err := c.do(ctx, http.MethodGet, at, nil)
	switch {
	case err != nil:
		return false, err
	case missing(status, body, noSuchCommit):
		return false, nil
	case status != http.StatusOK:
		return false, answered(status, body)
	}
	var answer struct {
		Contains *bool `json:"contains"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return false, fmt.Errorf("githost: an answer about a commit that is no JSON: %w", err)
	}
	if answer.Contains == nil {
		return false, fmt.Errorf("githost: an answer about a commit that does not say whether it is there")
	}
	return *answer.Contains, nil
}

// Commit is one commit of a branch, as far as this service reads it.
type Commit struct {
	Hash string `json:"hash"`
	// Date is when it was committed, by the clock of whoever did: the git host
	// tells neither the author's date nor when the commit was pushed.
	Date time.Time `json:"date"`
}

// UnmergedCommits are the commits of rev, a branch or a commit, that the main
// branch lacks, newest first and rev's own the first, at most a thousand.
func (c *Client) UnmergedCommits(ctx context.Context, slug, repository, rev string) ([]Commit, error) {
	at, err := repositoryPath(slug, repository, "/commits", url.Values{"branch": {rev}})
	if err != nil {
		return nil, err
	}
	status, body, err := c.do(ctx, http.MethodGet, at, nil)
	switch {
	case err != nil:
		return nil, err
	case status != http.StatusOK:
		return nil, answered(status, body)
	}
	var log struct {
		Parent  *string  `json:"parent"`
		Commits []Commit `json:"commits"`
	}
	if err := json.Unmarshal(body, &log); err != nil {
		return nil, fmt.Errorf("githost: a commit log that cannot be read: %w", err)
	}
	if log.Parent == nil || log.Commits == nil {
		return nil, fmt.Errorf("githost: the log of %s is not compared with a main branch", rev)
	}
	return log.Commits, nil
}
