// Package nodescontrol is this service's client of the nodes control service:
// which direct connections between nodes it suggests (qits-4986), and which
// nodes are in maintenance (nodes-144). Every call carries the service's own
// bearer.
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

// Node is a machine of the platform, by the name of its target.
type Node struct {
	Name string
	// Maintenance is the one that holds now, nil for none.
	Maintenance *Maintenance
}

// Maintenance of a node: it gets nothing new, and being away is expected.
type Maintenance struct {
	// Until is when it ends; nil when somebody has to end it.
	Until *time.Time
	// Reason is "" when none was given.
	Reason string
}

// Nodes are all nodes. An answer that is not wholly a list of them is an error.
func (c *Client) Nodes(ctx context.Context) ([]Node, error) {
	var list []struct {
		Target      string          `json:"target"`
		Maintenance json.RawMessage `json:"maintenance"`
	}
	if err := c.get(ctx, "/nodes/api/nodes", "nodes", &list); err != nil {
		return nil, err
	}
	if list == nil {
		return nil, errors.New("the nodes control service answered no list of nodes")
	}
	out := make([]Node, 0, len(list))
	for _, n := range list {
		if n.Target == "" || n.Maintenance == nil {
			return nil, errors.New("the nodes control service answered a node without a name, or without saying whether it is in maintenance")
		}
		var held *struct {
			Until  *time.Time `json:"until"`
			Reason string     `json:"reason"`
		}
		if err := json.Unmarshal(n.Maintenance, &held); err != nil {
			return nil, fmt.Errorf("the maintenance of the node %s is unreadable: %w", n.Target, err)
		}
		node := Node{Name: n.Target}
		if held != nil {
			node.Maintenance = &Maintenance{Until: held.Until, Reason: held.Reason}
		}
		out = append(out, node)
	}
	return out, nil
}

// SuggestionStates are the states of all suggestions by their ids. One that is
// missing is gone: its test failed since. An answer that is not wholly a list
// of suggestions is an error.
func (c *Client) SuggestionStates(ctx context.Context) (map[string]string, error) {
	var list []struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := c.get(ctx, "/nodes/api/suggestions", "suggestions", &list); err != nil {
		return nil, err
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

// get reads the JSON at path, which has what the errors name.
func (c *Client) get(ctx context.Context, path, what string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the nodes control service answered %d when asked for its %s", res.StatusCode, what)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(into); err != nil {
		return fmt.Errorf("the %s of the nodes control service are unreadable: %w", what, err)
	}
	return nil
}
