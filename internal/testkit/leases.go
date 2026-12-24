package testkit

import (
	"context"
	"fmt"
	"sync"

	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// Leases is a fake qits-system that tells its capacity.
type Leases struct {
	mu sync.Mutex
	// Err, when set, is every call's answer.
	Err error
	// Room is the workspace capacity Capacity answers; nil answers an
	// error.
	Room *systemleases.Capacity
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

// Tokens is a fake qits-idp tokens API.
type Tokens struct {
	mu      sync.Mutex
	Keep    bool // Delete answers false
	Deleted []string
	// Live is what List answers; ListFails fails it.
	Live      []idptokens.Live
	ListFails bool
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
