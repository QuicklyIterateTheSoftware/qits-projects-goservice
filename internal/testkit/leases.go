package testkit

import (
	"context"
	"fmt"
	"sync"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// Leases is a fake qits-system leases API: leases by id, in memory. A new
// lease takes State and Detail (QUEUED when State is unset). Err, when set,
// is every call's answer.
type Leases struct {
	mu      sync.Mutex
	n       int
	State   string
	Detail  string
	Err     error
	Linger  bool // End leaves a lease ENDING
	Leases  map[string]*systemleases.Lease
	Specs   map[string]systemleases.Spec
	Ended   []string
	Reasons map[string]string // the reason each lease was ended with
	Purged  []string
	Created int
	// Refreshed are the leases refreshed; RefreshErr is a refresh's answer.
	Refreshed  []string
	RefreshErr error
	// Room is the workspace capacity Capacity answers; nil answers an
	// error.
	Room *systemleases.Capacity
	// Machines are the targets Targets answers.
	Machines []systemleases.Target
}

func (l *Leases) init() {
	if l.Leases == nil {
		l.Leases = map[string]*systemleases.Lease{}
		l.Specs = map[string]systemleases.Spec{}
	}
}

// Create grants a lease in State.
func (l *Leases) Create(_ context.Context, r systemleases.Request) (*systemleases.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	l.init()
	l.n++
	l.Created++
	state := l.State
	if state == "" {
		state = systemleases.Queued
	}
	lease := &systemleases.Lease{ID: fmt.Sprintf("1ea5e000-0000-4000-8000-%012d", l.n), OwnerApp: systemleases.OwnerApp,
		OwnerRef: r.ProjectID, WorkKey: systemleases.WorkKey(r.ProjectID), SlotType: systemleases.SlotType, State: state,
		Detail: l.Detail, SpecHash: fmt.Sprintf("hash-%d", l.n), RequestedAt: time.Now().UTC()}
	l.Leases[lease.ID] = lease
	l.Specs[lease.ID] = r.Spec
	c := *lease
	return &c, nil
}

// Get is the lease, nil for none.
func (l *Leases) Get(_ context.Context, id string) (*systemleases.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	if lease, ok := l.Leases[id]; ok {
		c := *lease
		return &c, nil
	}
	return nil, nil
}

// List is every lease.
func (l *Leases) List(context.Context) ([]systemleases.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	out := []systemleases.Lease{}
	for _, lease := range l.Leases {
		out = append(out, *lease)
	}
	return out, nil
}

// ReplaceSpec records the new spec.
func (l *Leases) ReplaceSpec(_ context.Context, id string, spec systemleases.Spec) (*systemleases.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	lease, ok := l.Leases[id]
	if !ok {
		return nil, &systemleases.Refused{Status: 404, Message: "no lease " + id}
	}
	l.Specs[id] = spec
	c := *lease
	return &c, nil
}

// Refresh records the refresh and answers the lease at its next
// generation.
func (l *Leases) Refresh(ctx context.Context, id string) (*systemleases.Lease, error) {
	l.mu.Lock()
	if l.RefreshErr != nil {
		l.mu.Unlock()
		return nil, l.RefreshErr
	}
	l.Refreshed = append(l.Refreshed, id)
	if lease, ok := l.Leases[id]; ok {
		gen := int64(1)
		if lease.Generation != nil {
			gen = *lease.Generation + 1
		}
		lease.Generation = &gen
	}
	l.mu.Unlock()
	return l.Get(ctx, id)
}

// Resolvers sets what a lease's listing says of its resolvers.
func (l *Leases) Resolvers(id string, stale bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if lease, ok := l.Leases[id]; ok {
		lease.ResolversStale = &stale
	}
}

// End ends the lease at once.
func (l *Leases) End(_ context.Context, id, reason string) (*systemleases.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	l.Ended = append(l.Ended, id)
	lease, ok := l.Leases[id]
	if !ok {
		return nil, nil
	}
	if l.Reasons == nil {
		l.Reasons = map[string]string{}
	}
	l.Reasons[id] = reason
	lease.State = systemleases.Ended
	if l.Linger {
		lease.State = systemleases.Ending
	}
	c := *lease
	return &c, nil
}

// PurgeWorkVolume records the purge.
func (l *Leases) PurgeWorkVolume(_ context.Context, key string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return false, l.Err
	}
	l.Purged = append(l.Purged, key)
	return true, nil
}

// Capacity answers Room, or an error when it is nil or Err is set.
func (l *Leases) Capacity(context.Context, string) (*systemleases.Capacity, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	if l.Room == nil {
		return nil, fmt.Errorf("no capacity")
	}
	c := *l.Room
	return &c, nil
}

// Targets are Machines.
func (l *Leases) Targets(context.Context) ([]systemleases.Target, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	return l.Machines, nil
}

// Set moves a lease's state and detail.
func (l *Leases) Set(id, state, detail string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if lease, ok := l.Leases[id]; ok {
		lease.State, lease.Detail = state, detail
	}
}

// Spec is the spec a lease runs.
func (l *Leases) Spec(id string) systemleases.Spec {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Specs[id]
}

// Tokens is a fake qits-idp tokens API: every commission is granted
// tok-<kind>-<n>, unless Fail.
type Tokens struct {
	mu      sync.Mutex
	n       int
	Fail    bool
	Keep    bool     // Delete answers false
	Minted  []string // kind of each commission
	Deleted []string
	// Live is what List answers; ListFails fails it.
	Live      []idptokens.Live
	ListFails bool
}

// Commission mints a token.
func (k *Tokens) Commission(_ context.Context, kind, _ string, _ map[string]string, _ []string) (idptokens.Issued, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.Fail {
		return idptokens.Issued{}, fmt.Errorf("refused")
	}
	k.n++
	k.Minted = append(k.Minted, kind)
	return idptokens.Issued{TokenID: fmt.Sprintf("id-%s-%d", kind, k.n), Token: fmt.Sprintf("secret-%s-%d", kind, k.n),
		Subject: fmt.Sprintf("tok-%s-%d", kind, k.n)}, nil
}

// Delete records the delete.
func (k *Tokens) Delete(_ context.Context, id string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.Deleted = append(k.Deleted, id)
	return !k.Keep
}

// List answers Live.
func (k *Tokens) List(context.Context) ([]idptokens.Live, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.Live, !k.ListFails
}
