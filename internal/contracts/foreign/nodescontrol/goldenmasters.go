// Package nodescontrol is a committed copy of nodes-control-goservice's golden
// masters, at module version v0.20261224.131525, from project nodes.
//
// It is a copy because no repository of the project qits may name a module of
// another project in go.mod (qits-5163). nodes-control-goservice verifies this
// service's published pact in its own release (fetch deployed pacts), so the
// copy only has to describe what this service calls. It is refreshed by hand,
// by copying the released module's golden-masters/, when this service's calls
// to it change.
package nodescontrol

import "embed"

// FS holds the golden-masters directory.
//
//go:embed all:golden-masters
var FS embed.FS
