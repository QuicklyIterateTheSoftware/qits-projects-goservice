package assignees

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
)

// IdpUsers reads the users from qits-idp with the service's own bearer
// (qits:system).
type IdpUsers struct {
	// BaseURL is the idp's base, e.g. https://idp.qits.<domain>/idp.
	BaseURL string
	// HTTP makes the call; it adds the bearer.
	HTTP *http.Client
}

// NewIdpUsers reads from the idp at base, sending the bearer of tokens.
func NewIdpUsers(base string, tokens httpx.TokenSource) *IdpUsers {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &IdpUsers{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 5 * time.Second}}
}

// Users are the users: people, no service client and no agent.
func (c *IdpUsers) Users(ctx context.Context) ([]Person, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/user-subjects", nil)
	if err != nil {
		return nil, err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	switch {
	case err != nil:
		return nil, err
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("qits-idp refused the list of users with %d", res.StatusCode)
	}
	var out []Person
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("qits-idp answered a list of users that is unreadable: %w", err)
	}
	return out, nil
}
