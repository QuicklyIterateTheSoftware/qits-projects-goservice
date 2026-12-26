// Package systemleases is this service's client of the workspace capacity:
// how many more workspaces can start now. qits-workspaces answers it
// (GET /workspaces/api/capacity, qits-5341) in the shape of qits-system's
// WORKSPACE capacity (Java targethost/SystemLeases), which this service read
// before and whose name the package keeps: qits-system's leases on the targets
// no placement node names, and the free memory of each placement node of
// nodes-control. Every call carries the service's own bearer.
package systemleases

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
)

// Refused is a call qits-workspaces refused or could not be asked. Status is
// -1 when it was never asked.
type Refused struct {
	Status  int
	Message string
}

func (r *Refused) Error() string { return r.Message }

// CapacityReader reads how many more leases the targets can grant.
type CapacityReader interface {
	// Capacity of slotType (GET /workspaces/api/capacity, WORKSPACE only);
	// an error when it cannot be read.
	Capacity(ctx context.Context, slotType string) (*Capacity, error)
}

// WorkspaceSlot is the slot type of a workspace lease.
const WorkspaceSlot = "WORKSPACE"

// TargetCapacity is one target's part of a capacity reading.
type TargetCapacity struct {
	Name      string
	Held      int
	Grantable int
	Detail    string
}

// Capacity is how many more leases of one slot type the targets can grant
// now (qits-workspaces' WorkspaceCapacity, in the shape of Java
// SystemLeases.Capacity): Grantable is the targets' sum; Held the lease
// targets' GRANTED, RUNNING and ENDING leases and the workspace containers
// on nodes; Queued qits-system's QUEUED leases. A target is a lease target of
// qits-system or a placement node.
type Capacity struct {
	Grantable, Held, Queued int
	Targets                 []TargetCapacity
}

// Client calls qits-workspaces.
type Client struct {
	// BaseURL is qits-workspaces' origin, e.g. https://workspaces.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for qits-workspaces at base, sending the bearer of
// tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 10 * time.Second}}
}

// Capacity reads the targets' capacity of slotType, which is WorkspaceSlot:
// qits-workspaces knows no other. An answer without a whole grantable is
// unreadable.
func (c *Client) Capacity(ctx context.Context, slotType string) (*Capacity, error) {
	what := "read the targets' " + slotType + " capacity"
	if slotType != WorkspaceSlot {
		return nil, &Refused{Status: -1, Message: "qits-workspaces could not be asked to " + what + ": it knows only " + WorkspaceSlot}
	}
	answer, err := c.get(ctx, "/capacity", what)
	if err != nil {
		return nil, err
	}
	var w struct {
		Grantable any `json:"grantable"`
		Held      any `json:"held"`
		Queued    any `json:"queued"`
		Targets   []struct {
			Name      any `json:"name"`
			Held      any `json:"held"`
			Grantable any `json:"grantable"`
			Detail    any `json:"detail"`
		} `json:"targets"`
	}
	if len(answer) == 0 || json.Unmarshal(answer, &w) != nil {
		return nil, unreadable(what)
	}
	grantable, ok := whole(w.Grantable)
	if !ok {
		return nil, unreadable(what)
	}
	out := &Capacity{Grantable: grantable, Targets: []TargetCapacity{}}
	out.Held, _ = whole(w.Held)
	out.Queued, _ = whole(w.Queued)
	for _, t := range w.Targets {
		held, _ := whole(t.Held)
		g, _ := whole(t.Grantable)
		out.Targets = append(out.Targets, TargetCapacity{Name: text(t.Name), Held: held, Grantable: g,
			Detail: strings.TrimSpace(text(t.Detail))})
	}
	return out, nil
}

// whole is v when it is a whole JSON number.
func whole(v any) (int, bool) {
	n, ok := v.(float64)
	if !ok || n != float64(int(n)) {
		return 0, false
	}
	return int(n), true
}

// get reads path of qits-workspaces' API; the answer is nil when it has no body.
func (c *Client) get(ctx context.Context, path, what string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/workspaces/api"+path, nil)
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-workspaces could not be asked to " + what + ": " + err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-workspaces could not be asked to " + what + ": " + err.Error()}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-workspaces' answer when asked to " + what + " could not be read"}
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := fmt.Sprintf("qits-workspaces answered %d when asked to %s", res.StatusCode, what)
		if e.Message != "" {
			msg += ": " + e.Message
		}
		return nil, &Refused{Status: res.StatusCode, Message: msg}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	if !json.Valid(raw) {
		return nil, &Refused{Status: res.StatusCode, Message: "qits-workspaces' answer when asked to " + what + " is not JSON"}
	}
	return raw, nil
}

func unreadable(what string) error {
	return &Refused{Status: http.StatusOK, Message: "qits-workspaces' answer when asked to " + what + " is unreadable"}
}

// text is v when it is a string, else "".
func text(v any) string {
	s, _ := v.(string)
	return s
}
