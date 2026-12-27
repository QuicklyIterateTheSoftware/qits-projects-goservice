// Package systemtargets is this service's client of qits-system's targets:
// which of them are in maintenance (qits-5515). Every call carries the
// service's own bearer. The capacity of the targets is internal/systemleases.
package systemtargets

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

// Target is a target host, by its name.
type Target struct {
	Name        string
	Maintenance Maintenance
}

// Maintenance says whether a target is in maintenance now. While it is, it
// takes no new lease, and being disconnected is expected.
type Maintenance struct {
	Active bool
	// Until is when it ends; nil when somebody has to end it, or it is not
	// active.
	Until *time.Time
	// Reason and StartedBy are "" when none was given.
	Reason, StartedBy string
}

// Client calls qits-system.
type Client struct {
	// BaseURL is its origin, e.g. https://system.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for qits-system at base, sending the bearer of tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 10 * time.Second}}
}

// Targets are all targets, by name. An answer that is not wholly a list of
// them is an error.
func (c *Client) Targets(ctx context.Context) ([]Target, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/system/api/targets", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("qits-system could not be asked for its targets: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("the targets of qits-system could not be read: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("qits-system answered %d when asked for its targets: %s", res.StatusCode, clip(raw))
	}
	var list []struct {
		Name        string `json:"name"`
		Maintenance *struct {
			Active    *bool      `json:"active"`
			Until     *time.Time `json:"until"`
			Reason    string     `json:"reason"`
			StartedBy string     `json:"startedBy"`
		} `json:"maintenance"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("the targets of qits-system are unreadable: %w", err)
	}
	if list == nil {
		return nil, errors.New("qits-system answered no list of targets")
	}
	out := make([]Target, 0, len(list))
	for _, t := range list {
		if t.Name == "" || t.Maintenance == nil || t.Maintenance.Active == nil {
			return nil, errors.New("qits-system answered a target without a name, or without saying whether it is in maintenance")
		}
		m := t.Maintenance
		out = append(out, Target{Name: t.Name, Maintenance: Maintenance{Active: *m.Active, Until: m.Until, Reason: m.Reason, StartedBy: m.StartedBy}})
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
