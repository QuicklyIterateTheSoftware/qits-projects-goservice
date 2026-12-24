// Package idptokens is this service's client of qits-idp's commissioned
// tokens, <idp>/api/tokens (Java's idphost.IdpTokens). It lists and deletes what
// is left of the tokens this service commissioned for desks and refinement
// rooms; qits-workspaces commissions what their agents run on (qits-4854).
// Every call carries HTTP Basic with the service's own client id and secret.
package idptokens

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Live is one live token of this service's, as a listing reads it. Never a value.
type Live struct {
	TokenID, ContextKind, ContextID string
	// CreatedAt is the zero time when qits-idp answered none.
	CreatedAt time.Time
}

// Client calls qits-idp's tokens API.
type Client struct {
	// BaseURL is the idp's base, e.g. https://idp.qits.<domain>/idp.
	BaseURL          string
	ClientID, Secret string
	HTTP             *http.Client
}

// New is a client of the idp at base, with Java's timeouts: 2 seconds to
// connect, 10 for the whole request (qits.projects.agent-credentials.request-timeout).
func New(base, clientID, secret string) *Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	return &Client{BaseURL: strings.TrimRight(base, "/"), ClientID: clientID, Secret: secret,
		HTTP: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: dialer.DialContext}}}
}

func (c *Client) enabled() bool { return c != nil && strings.TrimSpace(c.Secret) != "" }

// notFound is the code, in the field error, of qits-idp's 404 for a token it
// does not hold.
const notFound = "not_found"

// Delete deletes a token; true when it is gone: deleted, or not held any more
// by qits-idp's own code. Any other 404 is a failure (qits-4626). One attempt:
// a failure is left for the reconcile.
func (c *Client) Delete(ctx context.Context, tokenID string) bool {
	if !c.enabled() || blank(tokenID) {
		return false
	}
	status, answer, err := c.do(ctx, http.MethodDelete, "/"+url.PathEscape(tokenID))
	if err != nil {
		return false
	}
	if status == http.StatusNotFound {
		var refusal struct {
			Error string `json:"error"`
		}
		return json.Unmarshal(answer, &refusal) == nil && refusal.Error == notFound
	}
	return status == http.StatusNoContent || status == http.StatusOK
}

// List answers every live token this service owns; ok is false when it could
// not be read, which is not the same as an empty list: a reconcile deletes
// from the answer, so a failed listing must delete nothing.
func (c *Client) List(ctx context.Context) (live []Live, ok bool) {
	if !c.enabled() {
		return nil, false
	}
	status, answer, err := c.do(ctx, http.MethodGet, "")
	if err != nil || status != http.StatusOK {
		return nil, false
	}
	var rows []struct {
		TokenID     string `json:"tokenId"`
		ContextKind string `json:"contextKind"`
		ContextID   string `json:"contextId"`
		CreatedAt   string `json:"createdAt"`
	}
	if json.Unmarshal(answer, &rows) != nil {
		return nil, false
	}
	live = []Live{}
	for _, r := range rows {
		if blank(r.TokenID) {
			continue
		}
		created, _ := time.Parse(time.RFC3339Nano, r.CreatedAt)
		live = append(live, Live{TokenID: r.TokenID, ContextKind: r.ContextKind, ContextID: r.ContextID, CreatedAt: created})
	}
	return live, true
}

func (c *Client) do(ctx context.Context, method, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+"/api/tokens"+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(c.ClientID, c.Secret)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return res.StatusCode, raw, err
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }
