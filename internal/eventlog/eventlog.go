// Package eventlog is this service's own read of qits-events' log: when an
// event was last published (qits-5552). What it listens to comes by the
// eventstream library. Every call carries the service's own bearer.
package eventlog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
)

// Client calls qits-events.
type Client struct {
	// BaseURL is its origin, e.g. https://events.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for qits-events at base, sending the bearer of tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 10 * time.Second}}
}

// Last is when the newest event with that name occurred whose payload has each
// of attrs, as key=value; nil for none since then. A zero since is any time.
func (c *Client) Last(ctx context.Context, name string, since time.Time, attrs ...string) (*time.Time, error) {
	// Only the first is used. 50 is the read that qits-events recorded, so a pact holds it.
	q := url.Values{"name": {name}, "order": {"desc"}, "limit": {"50"}, "attr": attrs}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339Nano))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/events/api/events?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("qits-events could not be asked for the last %s: %w", name, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("qits-events answered %d when asked for the last %s", res.StatusCode, name)
	}
	var page struct {
		Events *[]struct {
			OccurredAt time.Time `json:"occurredAt"`
		} `json:"events"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("the last %s of qits-events could not be read: %w", name, err)
	}
	switch {
	case page.Events == nil:
		return nil, fmt.Errorf("qits-events answered no list of events when asked for the last %s", name)
	case len(*page.Events) == 0:
		return nil, nil
	}
	return &(*page.Events)[0].OccurredAt, nil
}
