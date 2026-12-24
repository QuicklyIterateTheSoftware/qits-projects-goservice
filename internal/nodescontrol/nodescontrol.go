// Package nodescontrol is this service's client of the nodes control service:
// which direct connections between nodes it suggests (qits-4986). Every call
// carries the service's own bearer.
package nodescontrol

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

// Client calls the nodes control service.
type Client struct {
	// BaseURL is its origin, e.g. https://nodes.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for the control service at base, sending the bearer of
// tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 10 * time.Second}}
}

// SuggestionStates are the states of all suggestions by their ids. One that is
// missing is gone: its test failed since. An answer that is not wholly a list
// of suggestions is an error.
func (c *Client) SuggestionStates(ctx context.Context) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/nodes/api/suggestions", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the nodes control service answered %d when asked for its suggestions", res.StatusCode)
	}
	var list []struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("the suggestions of the nodes control service are unreadable: %w", err)
	}
	if list == nil {
		return nil, errors.New("the nodes control service answered no list of suggestions")
	}
	states := make(map[string]string, len(list))
	for _, s := range list {
		if s.ID == "" || s.State == "" {
			return nil, errors.New("the nodes control service answered a suggestion without an id or a state")
		}
		states[strings.ToLower(s.ID)] = s.State
	}
	return states, nil
}
