package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// How much of the usage limits of each harness's provider is used (qits-5705), as the status lines of its agents say.

// WaitsForQuota: the worker's harness stopped at a usage limit of its provider and waits for the reset. Until and
// Window are not always known.
type WaitsForQuota struct {
	Since  time.Time  `json:"since"`
	Until  *time.Time `json:"until"`
	Window string     `json:"window"`
}

// ProviderQuota is the newest value of one limit. Group is the group of models it is for, "" for all; Window is
// FIVE_HOUR or WEEKLY.
type ProviderQuota struct {
	Harness     string     `json:"harness"`
	Group       string     `json:"group"`
	Window      string     `json:"window"`
	UsedPercent float64    `json:"usedPercent"`
	ResetsAt    *time.Time `json:"resetsAt"`
	ReportedAt  time.Time  `json:"reportedAt"`
}

// Quotas are the limits that are known, and which group the workers of a harness use; nil where that is not known.
type Quotas struct {
	Quotas    []ProviderQuota `json:"quotas"`
	Harnesses []struct {
		Harness string  `json:"harness"`
		Group   *string `json:"group"`
	} `json:"harnesses"`
}

// Quotas asks for the limits. A qits-workspaces from before qits-5715 does not know them, which is an error too.
func (c *Client) Quotas(ctx context.Context) (Quotas, error) {
	var out Quotas
	status, body, err := c.do(ctx, agentTimeout, http.MethodGet, "/workspaces/api/quotas", nil)
	switch {
	case err != nil:
		return out, err
	case status != http.StatusOK:
		return out, fmt.Errorf("qits-workspaces refused the quotas with %d: %s", status, clip(body))
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Quotas{}, fmt.Errorf("qits-workspaces answered quotas that are unreadable: %w", err)
	}
	if out.Quotas == nil {
		return Quotas{}, errors.New("qits-workspaces answered no quotas: " + clip(body))
	}
	return out, nil
}
