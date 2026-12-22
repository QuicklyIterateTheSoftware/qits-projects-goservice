// Package githost is this service's client of the githost, which owns the
// repositories: a repository row, a project's repository rows, and a file at a
// revision. Every call carries the service's own bearer.
package githost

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
)

// Repository is the githost's repository row, as far as this service reads it.
type Repository struct {
	ID          string  `json:"id"`
	ProjectID   string  `json:"projectId"`
	ProjectSlug string  `json:"projectSlug"`
	Name        *string `json:"name"`
	MainBranch  *string `json:"mainBranch"`
	Archetype   *string `json:"archetype"`
	Archived    bool    `json:"archived"`
}

// Main is the repository's main branch, "main" when the row names none.
func (r Repository) Main() string {
	if r.MainBranch == nil || strings.TrimSpace(*r.MainBranch) == "" {
		return "main"
	}
	return *r.MainBranch
}

// ErrNotFound means the githost named the thing asked for as missing, by its
// code. A 404 without it (a gateway, a service that is starting) is a failure
// like any other.
var ErrNotFound = errors.New("githost: not found")

// The codes of the githost's 404s, in the field error.
const (
	noSuchRepository = "no-such-repository"
	noSuchRev        = "no-such-rev"
	noSuchPath       = "no-such-path"
	noSuchProject    = "no-such-project"
)

// missing tells whether the answer is the githost's 404 with one of codes.
// Its callers reset a configuration, close a ticket or drop a project on it,
// so the status alone is not enough (qits-4626).
func missing(status int, body []byte, codes ...string) bool {
	var answer struct {
		Error string `json:"error"`
	}
	return status == http.StatusNotFound && json.Unmarshal(body, &answer) == nil && slices.Contains(codes, answer.Error)
}

// InsistPause is how long Insist waits before it asks again.
var InsistPause = time.Second

// insistTimes is how often Insist asks before it gives up.
const insistTimes = 3

// Insist makes a read no later pass repeats: again after a failure, a pause
// apart, up to insistTimes. ErrNotFound is an answer, not a failure.
func Insist(ctx context.Context, read func() error) error {
	for i := 1; ; i++ {
		err := read()
		if err == nil || errors.Is(err, ErrNotFound) || i == insistTimes {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(InsistPause):
		}
	}
}

// Client calls the githost. Every call carries the service's own bearer.
type Client struct {
	// BaseURL is the githost's origin, e.g. https://githost.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for the githost at base, sending the bearer of tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 60 * time.Second}}
}

// Repository reads the repository row; ErrNotFound when there is none.
func (c *Client) Repository(ctx context.Context, repoID string) (Repository, error) {
	var answer struct {
		Repository Repository `json:"repository"`
	}
	status, body, err := c.do(ctx, http.MethodGet, "/githost/api/repository-records/"+url.PathEscape(repoID), nil)
	switch {
	case err != nil:
		return Repository{}, err
	case missing(status, body, noSuchRepository):
		return Repository{}, ErrNotFound
	case status != http.StatusOK:
		return Repository{}, answered(status, body)
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return Repository{}, fmt.Errorf("githost: a repository row that is no JSON: %w", err)
	}
	return answer.Repository, nil
}

// ProjectRepositories reads a project's repository rows; project is its id or slug.
func (c *Client) ProjectRepositories(ctx context.Context, project string) ([]Repository, error) {
	var answer struct {
		Repositories []Repository `json:"repositories"`
	}
	status, body, err := c.do(ctx, http.MethodGet, "/githost/api/projects/"+url.PathEscape(project)+"/repositories", nil)
	switch {
	case err != nil:
		return nil, err
	case status != http.StatusOK:
		return nil, answered(status, body)
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("githost: a repository list that is no JSON: %w", err)
	}
	return answer.Repositories, nil
}

// File reads one text file at rev; ErrNotFound when the githost names the
// repository, the revision (an empty repository has none) or the path as missing.
func (c *Client) File(ctx context.Context, repoID, rev, path string) (string, error) {
	q := url.Values{"rev": {rev}, "path": {path}}
	status, body, err := c.do(ctx, http.MethodGet, "/githost/api/repositories/"+url.PathEscape(repoID)+"/file?"+q.Encode(), nil)
	switch {
	case err != nil:
		return "", err
	case missing(status, body, noSuchRepository, noSuchRev, noSuchPath):
		return "", ErrNotFound
	case status != http.StatusOK:
		return "", answered(status, body)
	}
	var file struct {
		Binary  bool   `json:"binary"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &file); err != nil {
		return "", fmt.Errorf("githost: a file answer that is no JSON: %w", err)
	}
	if file.Binary {
		return "", fmt.Errorf("githost: %s at %s is binary", path, rev)
	}
	return file.Content, nil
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
		return 0, nil, fmt.Errorf("githost: %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("githost: %s %s: %w", method, path, err)
	}
	return res.StatusCode, raw, nil
}

func answered(status int, body []byte) error {
	text := strings.TrimSpace(string(body))
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return fmt.Errorf("githost answered %d: %s", status, text)
}
