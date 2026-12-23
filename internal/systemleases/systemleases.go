// Package systemleases is this service's client of qits-system's leases API
// (Java targethost/SystemLeases and HttpSystemLeases): the front desks run
// in DESK leases there. Every call carries the service's own bearer; a lease
// belongs to the application that asked for it.
package systemleases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/httpx"
	"qits.wohlben.eu/qits-integrations-golib/ids"
)

// SlotType is the slot every desk lease asks for.
const SlotType = "DESK"

// OwnerApp is this service as qits-system names a lease's owner: the subject
// of its idp client without the environment. It is the application name the
// deployer derives (.config/qits/deployments.yml).
const OwnerApp = "qits-projects-goservice"

// WorkKey is the work volume key of a project's desk: the volume every lease
// of the desk mounts, kept between leases.
func WorkKey(projectID string) string { return "desk-" + projectID }

// The lease states qits-system answers. Any other value reads as Unknown.
const (
	Queued  = "QUEUED"
	Granted = "GRANTED"
	Running = "RUNNING"
	Exited  = "EXITED"
	Failed  = "FAILED"
	Ending  = "ENDING"
	Ended   = "ENDED"
	Unknown = "UNKNOWN"
)

var states = map[string]bool{Queued: true, Granted: true, Running: true, Exited: true, Failed: true, Ending: true, Ended: true}

// State is s as a lease state, Unknown when it is none.
func State(s string) string {
	if u := strings.ToUpper(strings.TrimSpace(s)); states[u] {
		return u
	}
	return Unknown
}

// Limits are a lease container's resource limits; an unset one is left out.
type Limits struct {
	Memory      string `json:"memory,omitempty"`
	MemorySwap  string `json:"memorySwap,omitempty"`
	PidsLimit   *int64 `json:"pidsLimit,omitempty"`
	Cpus        string `json:"cpus,omitempty"`
	OomScoreAdj *int   `json:"oomScoreAdj,omitempty"`
}

// Spec is what a lease container runs. Env holds credentials: never log
// it, never put it in an error.
type Spec struct {
	Image  string            `json:"image"`
	Env    map[string]string `json:"env"`
	User   string            `json:"user,omitempty"`
	Limits *Limits           `json:"limits,omitempty"`
	// Project is the project whose session files the container sees, and no
	// other project's (qits-4739).
	Project string `json:"project,omitempty"`
}

// String names the image only.
func (s Spec) String() string { return "Spec[image=" + s.Image + ", user=" + s.User + "]" }

// GoString names the image only.
func (s Spec) GoString() string { return s.String() }

// Adopt names a legacy container and volume the lease takes over.
type Adopt struct {
	Container string `json:"container"`
	Volume    string `json:"volume"`
}

// Request asks for a project's desk lease.
type Request struct {
	ProjectID   string
	Spec        Spec
	Adopt       *Adopt
	PinTargetID string
}

// Lease is a lease as qits-system answers it, as far as this service reads it.
type Lease struct {
	ID             string
	OwnerApp       string
	OwnerRef       string
	WorkKey        string
	SlotType       string
	State          string
	TargetID       string
	Detail         string
	SpecHash       string
	RequestedAt    time.Time
	ResolversStale *bool
	Generation     *int64
}

// Target is a target as far as a legacy desk's pin reads it.
type Target struct {
	ID              string
	Name            string
	EngineID        string
	Hostname        string
	DeskReservation int
}

// Refused is a call qits-system refused or could not be asked. Status is
// -1 when it was never asked.
type Refused struct {
	Status  int
	Code    string
	Message string
	// said is the message of qits-system's own answer, "" when it had none.
	said string
}

func (r *Refused) Error() string { return r.Message }

// The codes of the 404s that name a thing as missing (qits-4385).
const (
	codeNoSuchLease      = "NO_SUCH_LEASE"
	codeNoSuchWorkVolume = "NO_SUCH_WORK_VOLUME"
)

// missing tells whether err is the 404 that names the thing asked for as
// missing: by code, or, when the answer has no code (a qits-system before
// qits-4385), by its exact sentence. A desk drops its lease on it, so a 404
// for any other reason (a wrong path, a proxy) is a failure (qits-4388).
func missing(err error, code, sentence string) bool {
	var r *Refused
	return errors.As(err, &r) && r.Status == http.StatusNotFound &&
		(r.Code == code || r.Code == "" && r.said == sentence)
}

// Permanent is a refusal asking again will not change: a 4xx other than
// 409.
func (r *Refused) Permanent() bool {
	return r.Status >= 400 && r.Status < 500 && r.Status != http.StatusConflict
}

// Leases is qits-system's leases API as the desks use it. A *Refused is the
// only error.
type Leases interface {
	Create(ctx context.Context, r Request) (*Lease, error)
	// Get is nil when there is no such lease.
	Get(ctx context.Context, leaseID string) (*Lease, error)
	List(ctx context.Context) ([]Lease, error)
	ReplaceSpec(ctx context.Context, leaseID string, spec Spec) (*Lease, error)
	Refresh(ctx context.Context, leaseID string) (*Lease, error)
	// End is nil when there is no such lease. qits-system keeps reason, when
	// not "", as the lease's detail.
	End(ctx context.Context, leaseID, reason string) (*Lease, error)
	// PurgeWorkVolume is false when there was no such volume.
	PurgeWorkVolume(ctx context.Context, workKey string) (bool, error)
	Targets(ctx context.Context) ([]Target, error)
	CapacityReader
}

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

// Create asks for a desk lease.
func (c *Client) Create(ctx context.Context, r Request) (*Lease, error) {
	body := map[string]any{"slotType": SlotType, "ownerRef": r.ProjectID, "workKey": WorkKey(r.ProjectID), "priority": 0,
		"spec": r.Spec}
	if r.PinTargetID != "" {
		body["pinTargetId"] = r.PinTargetID
	}
	if r.Adopt != nil {
		body["adopt"] = r.Adopt
	}
	answer, err := c.do(ctx, http.MethodPost, "/leases", body, "ask for a lease for the desk of "+r.ProjectID)
	if err != nil {
		return nil, err
	}
	return lease(answer)
}

// Get reads a lease.
func (c *Client) Get(ctx context.Context, leaseID string) (*Lease, error) {
	return c.optional(ctx, http.MethodGet, leaseID, "", "read lease "+leaseID)
}

// List lists this service's leases.
func (c *Client) List(ctx context.Context) ([]Lease, error) {
	answer, err := c.do(ctx, http.MethodGet, "/leases", nil, "list this service's leases")
	if err != nil {
		return nil, err
	}
	var raw []json.RawMessage
	if len(answer) > 0 {
		if err := json.Unmarshal(answer, &raw); err != nil {
			return nil, unreadable("list this service's leases")
		}
	}
	out := make([]Lease, 0, len(raw))
	for _, r := range raw {
		l, err := lease(r)
		if err != nil {
			return nil, err
		}
		if l != nil {
			out = append(out, *l)
		}
	}
	return out, nil
}

// ReplaceSpec rolls a lease onto a new spec.
func (c *Client) ReplaceSpec(ctx context.Context, leaseID string, spec Spec) (*Lease, error) {
	answer, err := c.do(ctx, http.MethodPut, "/leases/"+url.PathEscape(leaseID)+"/spec", map[string]any{"spec": spec},
		"roll lease "+leaseID)
	if err != nil {
		return nil, err
	}
	return lease(answer)
}

// Refresh recreates a lease's container on the same volume.
func (c *Client) Refresh(ctx context.Context, leaseID string) (*Lease, error) {
	answer, err := c.do(ctx, http.MethodPost, "/leases/"+url.PathEscape(leaseID)+"/refresh", nil, "refresh lease "+leaseID)
	if err != nil {
		return nil, err
	}
	return lease(answer)
}

// End ends a lease.
func (c *Client) End(ctx context.Context, leaseID, reason string) (*Lease, error) {
	query := ""
	if reason != "" {
		query = "?reason=" + url.QueryEscape(reason)
	}
	return c.optional(ctx, http.MethodDelete, leaseID, query, "end lease "+leaseID)
}

// PurgeWorkVolume removes a work volume this service owns.
func (c *Client) PurgeWorkVolume(ctx context.Context, workKey string) (bool, error) {
	_, err := c.do(ctx, http.MethodDelete, "/work-volumes/"+url.PathEscape(workKey), nil, "purge work volume "+workKey)
	if missing(err, codeNoSuchWorkVolume, "No work volume "+workKey) {
		return false, nil
	}
	return err == nil, err
}

// Capacity reads the targets' capacity of slotType. An answer without a
// whole grantable is unreadable.
func (c *Client) Capacity(ctx context.Context, slotType string) (*Capacity, error) {
	what := "read the targets' " + slotType + " capacity"
	answer, err := c.do(ctx, http.MethodGet, "/targets/capacity?slotType="+url.QueryEscape(slotType), nil, what)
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

// Targets lists the targets.
func (c *Client) Targets(ctx context.Context) ([]Target, error) {
	answer, err := c.do(ctx, http.MethodGet, "/targets", nil, "list the targets")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		EngineID     string `json:"engineId"`
		Hostname     string `json:"hostname"`
		Reservations struct {
			Desk int `json:"desk"`
		} `json:"reservations"`
	}
	if len(answer) > 0 {
		if err := json.Unmarshal(answer, &raw); err != nil {
			return nil, unreadable("list the targets")
		}
	}
	out := make([]Target, 0, len(raw))
	for _, t := range raw {
		out = append(out, Target{ID: uuid(t.ID), Name: t.Name, EngineID: strings.TrimSpace(t.EngineID),
			Hostname: strings.TrimSpace(t.Hostname), DeskReservation: t.Reservations.Desk})
	}
	return out, nil
}

// optional calls the lease's own path; nil when there is no such lease.
func (c *Client) optional(ctx context.Context, method, leaseID, query, what string) (*Lease, error) {
	answer, err := c.do(ctx, method, "/leases/"+url.PathEscape(leaseID)+query, nil, what)
	if missing(err, codeNoSuchLease, "No lease "+leaseID) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return lease(answer)
}

// do calls qits-system; the answer is nil when it has no body.
func (c *Client) do(ctx context.Context, method, path string, body any, what string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, &Refused{Status: -1, Message: "could not write the request to " + what}
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+"/system/api"+path, reader)
	if err != nil {
		return nil, &Refused{Status: -1, Message: "qits-system could not be asked to " + what + ": " + err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := fmt.Sprintf("qits-system answered %d when asked to %s", res.StatusCode, what)
		if e.Message != "" {
			msg += ": " + e.Message
		}
		return nil, &Refused{Status: res.StatusCode, Code: e.Code, Message: msg, said: e.Message}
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

// lease reads a lease answer; nil for none.
func lease(raw []byte) (*Lease, error) {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	var w struct {
		ID             any `json:"id"`
		OwnerApp       any `json:"ownerApp"`
		OwnerRef       any `json:"ownerRef"`
		WorkKey        any `json:"workKey"`
		SlotType       any `json:"slotType"`
		State          any `json:"state"`
		TargetID       any `json:"targetId"`
		Detail         any `json:"detail"`
		SpecHash       any `json:"specHash"`
		RequestedAt    any `json:"requestedAt"`
		ResolversStale any `json:"resolversStale"`
		Generation     any `json:"generation"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, unreadable("read a lease")
	}
	l := &Lease{ID: uuid(text(w.ID)), OwnerApp: text(w.OwnerApp), OwnerRef: text(w.OwnerRef), WorkKey: text(w.WorkKey),
		SlotType: text(w.SlotType), State: State(text(w.State)),
		TargetID: uuid(text(w.TargetID)), Detail: text(w.Detail), SpecHash: text(w.SpecHash)}
	if t, err := time.Parse(time.RFC3339Nano, text(w.RequestedAt)); err == nil {
		l.RequestedAt = t
	}
	if b, ok := w.ResolversStale.(bool); ok {
		l.ResolversStale = &b
	}
	if n, ok := w.Generation.(float64); ok && n == float64(int64(n)) {
		g := int64(n)
		l.Generation = &g
	}
	return l, nil
}

// text is v when it is a string, else "".
func text(v any) string {
	s, _ := v.(string)
	return s
}

// uuid is s when it is a UUID, in its canonical spelling; else "".
func uuid(s string) string {
	u, err := ids.Parse(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return u.String()
}
