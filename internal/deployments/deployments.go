// Package deployments is this service's client of qits-deployments: which
// deployments wait for somebody to start them (qits-5515). Every call carries
// the service's own bearer.
package deployments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
)

// Held is a deployment request that waits for its manual deployment. Who holds
// it, and why, is on its release request.
type Held struct {
	ID, Application, Version string
	// Variant is "" for the main application.
	Variant string
	// Environment is "" when it was deleted since; Repository and Project,
	// a slug, when no release named them.
	Environment, Repository, Project string
	// ReleaseRequest is the qualified id of its release request; "" when it is
	// not known.
	ReleaseRequest string
	CreatedAt      time.Time
	// AutoResolve is what it waits for to start by itself; nil when nothing
	// was set.
	AutoResolve *AutoResolve
}

// AutoResolve is what a held deployment waits for: ReleaseRequest, by its
// qualified id, or the Toggle that has to have Value.
type AutoResolve struct {
	ReleaseRequest string
	// Follows is the request that took the place of ReleaseRequest, and counts
	// in its stead; "" for none.
	Follows string
	Toggle  string
	Value   *bool
	// State is WAITING, MET, IMPOSSIBLE or NOT_USED.
	State string
	// Detail is why it can never be met, or why the last look at it failed.
	Detail string
}

// Client calls qits-deployments.
type Client struct {
	// BaseURL is its origin, e.g. https://deployments.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for qits-deployments at base, sending the bearer of
// tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 10 * time.Second}}
}

// HeldDeployments are the deployments of every project that wait for somebody
// to start them, newest first. An answer that is not wholly a list of them is
// an error.
func (c *Client) HeldDeployments(ctx context.Context) ([]Held, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/deployments/api/deployment-requests?held=true", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("qits-deployments could not be asked for the held deployments: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("the held deployments of qits-deployments could not be read: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("qits-deployments answered %d when asked for the held deployments: %s", res.StatusCode, clip(raw))
	}
	var answer struct {
		Requests *[]struct {
			ID              string    `json:"id"`
			ApplicationName string    `json:"applicationName"`
			Variant         string    `json:"variant"`
			Version         string    `json:"version"`
			EnvironmentName string    `json:"environmentName"`
			RepositoryName  string    `json:"repositoryName"`
			ProjectSlug     string    `json:"projectSlug"`
			ReleaseRequest  string    `json:"releaseRequestQualifiedId"`
			CreatedAt       time.Time `json:"createdAt"`
			AutoResolve     *struct {
				ReleaseRequest string `json:"releaseRequest"`
				Follows        string `json:"follows"`
				Toggle         string `json:"toggle"`
				Value          *bool  `json:"value"`
				State          string `json:"state"`
				Detail         string `json:"detail"`
			} `json:"autoResolve"`
		} `json:"deploymentRequests"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, fmt.Errorf("the held deployments of qits-deployments are unreadable: %w", err)
	}
	if answer.Requests == nil {
		return nil, errors.New("qits-deployments answered no list of held deployments")
	}
	out := make([]Held, 0, len(*answer.Requests))
	for _, r := range *answer.Requests {
		if r.ID == "" || r.ApplicationName == "" {
			return nil, errors.New("qits-deployments answered a held deployment without an id or an application")
		}
		h := Held{ID: r.ID, Application: r.ApplicationName, Variant: r.Variant, Version: r.Version, Environment: r.EnvironmentName,
			Repository: r.RepositoryName, Project: r.ProjectSlug, ReleaseRequest: r.ReleaseRequest, CreatedAt: r.CreatedAt}
		if a := r.AutoResolve; a != nil {
			h.AutoResolve = &AutoResolve{ReleaseRequest: a.ReleaseRequest, Follows: a.Follows, Toggle: a.Toggle, Value: a.Value,
				State: a.State, Detail: a.Detail}
		}
		out = append(out, h)
	}
	return out, nil
}

func clip(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
