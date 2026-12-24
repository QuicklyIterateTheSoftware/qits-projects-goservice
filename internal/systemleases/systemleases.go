// Package systemleases is this service's client of qits-system (Java
// targethost/SystemLeases): how many more leases its targets can grant. Every
// call carries the service's own bearer.
package systemleases

import (
	"bytes"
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

// Refused is a call qits-system refused or could not be asked. Status is
// -1 when it was never asked.
type Refused struct {
	Status  int
	Message string
}

func (r *Refused) Error() string { return r.Message }

// CapacityReader reads how many more leases the targets can grant.
type CapacityReader interface {
	// Capacity of slotType (GET /targets/capacity); an error when it
	// cannot be read.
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
// now, by qits-system's own rule (Java SystemLeases.Capacity): Grantable
// is the targets' sum; Held the type's GRANTED, RUNNING and ENDING leases;
// Queued its QUEUED ones.
type Capacity struct {
	Grantable, Held, Queued int
	Targets                 []TargetCapacity
}

// Client calls qits-system.
type Client struct {
	// BaseURL is qits-system's origin, e.g. https://system.qits.<domain>.
	BaseURL string
	// HTTP makes the calls; it adds the bearer.
	HTTP *http.Client
}

// New returns a client for qits-system at base, sending the bearer of
// tokens.
func New(base string, tokens httpx.TokenSource) *Client {
	base = strings.TrimRight(base, "/")
	t := &httpx.Transport{Tokens: tokens, AllowedHosts: []string{base}}
	return &Client{BaseURL: base, HTTP: &http.Client{Transport: t, Timeout: 10 * time.Second}}
}

// Capacity reads the targets' capacity of slotType. An answer without a
// whole grantable is unreadable.
func (c *Client) Capacity(ctx context.Context, slotType string) (*Capacity, error) {
	what := "read the targets' " + slotType + " capacity"
	answer, err := c.get(ctx, "/targets/capacity?slotType="+url.QueryEscape(slotType), what)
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

// get reads path of qits-system; the answer is nil when it has no body.
func (c *Client) get(ctx context.Context, path, what string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/system/api"+path, nil)
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-system could not be asked to " + what + ": " + err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-system could not be asked to " + what + ": " + err.Error()}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-system's answer when asked to " + what + " could not be read"}
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := fmt.Sprintf("qits-system answered %d when asked to %s", res.StatusCode, what)
		if e.Message != "" {
			msg += ": " + e.Message
		}
		return nil, &Refused{Status: res.StatusCode, Message: msg}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	if !json.Valid(raw) {
		return nil, &Refused{Status: res.StatusCode, Message: "qits-system's answer when asked to " + what + " is not JSON"}
	}
	return raw, nil
}

func unreadable(what string) error {
	return &Refused{Status: http.StatusOK, Message: "qits-system's answer when asked to " + what + " is unreadable"}
}

// text is v when it is a string, else "".
func text(v any) string {
	s, _ := v.(string)
	return s
}
