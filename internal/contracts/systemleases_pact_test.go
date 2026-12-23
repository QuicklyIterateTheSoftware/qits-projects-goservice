package contracts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	systemgoldenmasters "qits.wohlben.eu/qits-system-golden-masters"
)

// systemLeasesClient is the call site of the calls to qits-system's leases API.
const systemLeasesClient = "internal/systemleases.Client.do"

type bearer string

func (b bearer) Token(context.Context) (string, error) { return string(b), nil }

// leasesOf is the client the state's bearer names, against base.
func leasesOf(base string, op contracts.Operation) *systemleases.Client {
	return systemleases.New(base, bearer(strings.TrimPrefix(op.Params["authorization"], "Bearer ")))
}

// deskSpec is the spec of the desk lease the pact's requests carry: the
// shape a desk's spec has, its values fixed. The image sits under
// registry.qits.wohlben.eu/qits/workspace because qits-system admits a
// DESK lease only for an image under that prefix, and refuses any other. Its
// project is the one the lease's ownerRef names, as a desk's is.
var deskSpec = systemleases.Spec{Image: "registry.qits.wohlben.eu/qits/workspace:2026.1",
	Env: map[string]string{"QITS_TOKEN": "qits_tok_lease"}, User: "1000", Limits: &systemleases.Limits{Memory: "2g", MemorySwap: "2g"},
	Project: "00000000-0000-4000-8000-000000000003"}

// leaseFields are the parts of a lease answer a desk reads.
var leaseFields = []string{"id", "ownerRef", "slotType", "state", "targetId", "detail", "specHash", "requestedAt",
	"resolversStale", "generation"}

func each(prefix string, fields []string) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = prefix + f
	}
	return out
}

// systemLeasesPact is this service's calls to qits-system's leases API (a
// project's front desk runs in a DESK lease, qits-3395), from its golden
// masters. The requests' bodies are the ones this service sends: the
// recordings' are the provider's fixtures.
func systemLeasesPact(t *testing.T) contracts.ConsumerPact {
	system := contracts.MustReadGoldenMasters(t, systemgoldenmasters.FS, "qits-system-goservice")
	auth := map[string]string{"Authorization": "{authorization}"}
	create, err := json.Marshal(map[string]any{"slotType": "DESK", "ownerRef": "00000000-0000-4000-8000-000000000003",
		"workKey": "desk-00000000-0000-4000-8000-000000000003", "priority": 0, "spec": deskSpec})
	if err != nil {
		t.Fatal(err)
	}
	roll, err := json.Marshal(map[string]any{"spec": deskSpec})
	if err != nil {
		t.Fatal(err)
	}
	keeper := contracts.OnSchedule("desk.Keeper")
	read := func(state string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: keeper, State: state, OperationID: "getLease", Variant: state,
			Client: systemLeasesClient, RequestHeaders: auth, Consumes: leaseFields,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				l, err := leasesOf(base, op).Get(ctx, op.Params["leaseId"])
				if err == nil && (l == nil || l.ID != op.Params["leaseId"]) {
					err = fmt.Errorf("the lease reads %+v", l)
				}
				return err
			}}
	}
	ended := func(state string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: contracts.OnOperation("stopFrontDesk"), State: state, OperationID: "endLease",
			Variant: state, Client: systemLeasesClient, RequestHeaders: auth, Consumes: leaseFields,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				l, err := leasesOf(base, op).End(ctx, op.Params["leaseId"], "")
				if err == nil && l == nil {
					err = fmt.Errorf("no lease answered")
				}
				return err
			}}
	}
	rolled := func(state string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: keeper, State: state, OperationID: "replaceLeaseSpec", Variant: state,
			Client: systemLeasesClient, RequestHeaders: auth, Body: roll, BodyType: "application/json",
			Consumes: []string{"specHash"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				_, err := leasesOf(base, op).ReplaceSpec(ctx, op.Params["leaseId"], deskSpec)
				return err
			}}
	}
	// A desk's lease and work volume are gone on the 404's code (qits-4388), so
	// the pact binds the code itself; the message is not read beside it.
	gone := func(trigger contracts.Trigger, state, operation string, call func(ctx context.Context, c *systemleases.Client, op contracts.Operation) (gone bool, err error)) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: trigger, State: state, OperationID: operation, Variant: state,
			Client: systemLeasesClient, RequestHeaders: auth, Consumes: []string{"code"}, Exact: []string{"code"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				ok, err := call(ctx, leasesOf(base, op), op)
				if err == nil && !ok {
					err = fmt.Errorf("%s does not read as gone", operation)
				}
				return err
			}}
	}
	return system.Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnOperation("ensureFrontDesk"), State: "a queued desk lease",
			OperationID: "createLease", Client: systemLeasesClient, RequestHeaders: auth, Body: create,
			BodyType: "application/json", Consumes: leaseFields,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				l, err := leasesOf(base, op).Create(ctx, systemleases.Request{ProjectID: op.Params["ownerRef"], Spec: deskSpec})
				if err == nil && (l == nil || l.State != systemleases.Queued) {
					err = fmt.Errorf("the lease reads %+v", l)
				}
				return err
			}},
		read("a queued desk lease"),
		read("a running desk lease"),
		contracts.GoldenRow{Trigger: keeper, State: "a running desk lease", OperationID: "listLeases",
			Client: systemLeasesClient, RequestHeaders: auth, Consumes: each("$[*].", append([]string{"ownerApp", "workKey"}, leaseFields...)),
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				l, err := leasesOf(base, op).List(ctx)
				if err == nil && (len(l) != 1 || l[0].State != systemleases.Running || l[0].OwnerApp == "" || l[0].WorkKey != systemleases.WorkKey(l[0].OwnerRef)) {
					err = fmt.Errorf("the leases read %+v", l)
				}
				return err
			}},
		ended("a queued desk lease"),
		ended("a running desk lease"),
		// The keeper ends a lease no desk holds, and says why (qits-4627). The
		// detail is not bound: the recording was ended without a reason.
		contracts.GoldenRow{Trigger: keeper, State: "a running desk lease", OperationID: "endLease",
			Variant: "no desk holds it", Client: systemLeasesClient, RequestHeaders: auth,
			Query: map[string]string{"reason": "no desk holds it"}, Consumes: []string{"id", "state"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				l, err := leasesOf(base, op).End(ctx, op.Params["leaseId"], "no desk holds it")
				if err == nil && (l == nil || l.State != systemleases.Ending) {
					err = fmt.Errorf("the lease reads %+v", l)
				}
				return err
			}},
		rolled("a queued desk lease"),
		rolled("a running desk lease"),
		contracts.GoldenRow{Trigger: keeper, State: "a running desk lease", OperationID: "refreshLease",
			Client: systemLeasesClient, RequestHeaders: auth, Consumes: []string{"generation"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				_, err := leasesOf(base, op).Refresh(ctx, op.Params["leaseId"])
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("deleteFrontDesk"), State: "an unused desk work volume",
			OperationID: "purgeWorkVolume", Client: systemLeasesClient, RequestHeaders: auth,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				ok, err := leasesOf(base, op).PurgeWorkVolume(ctx, op.Params["workKey"])
				if err == nil && !ok {
					err = fmt.Errorf("the volume is not purged")
				}
				return err
			}},
		gone(keeper, "no such lease", "getLease",
			func(ctx context.Context, c *systemleases.Client, op contracts.Operation) (bool, error) {
				l, err := c.Get(ctx, op.Params["leaseId"])
				return l == nil, err
			}),
		gone(contracts.OnOperation("stopFrontDesk"), "no such lease", "endLease",
			func(ctx context.Context, c *systemleases.Client, op contracts.Operation) (bool, error) {
				l, err := c.End(ctx, op.Params["leaseId"], "")
				return l == nil, err
			}),
		gone(contracts.OnOperation("deleteFrontDesk"), "no such work volume", "purgeWorkVolume",
			func(ctx context.Context, c *systemleases.Client, op contracts.Operation) (bool, error) {
				ok, err := c.PurgeWorkVolume(ctx, op.Params["workKey"])
				return !ok, err
			}),
		contracts.GoldenRow{Trigger: contracts.OnOperation("ensureFrontDesk"), State: "a connected target with leases",
			// The request names no Authorization: the state grants no bearer, and
			// the provider's verifier supplies the operator's. The call still sends one.
			OperationID: "listTargets", Variant: "(legacy desk)", Client: systemLeasesClient,
			Consumes: []string{"$[*].id", "$[*].name", "$[*].engineId", "$[*].hostname", "$[*].reservations.desk"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				targets, err := systemleases.New(base, bearer("qits_tok_contract-qits-projects")).Targets(ctx)
				if err == nil && (len(targets) != 1 || targets[0].ID != op.Params["targetId"]) {
					err = fmt.Errorf("the targets read %+v", targets)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "a connected target with leases",
			// The desk's press checks the targets' workspace capacity (qits-3455).
			OperationID: "getTargetCapacity", Client: systemLeasesClient,
			Consumes: []string{"grantable", "held", "queued", "$.targets[*].name", "$.targets[*].held",
				"$.targets[*].grantable", "$.targets[*].detail"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c, err := systemleases.New(base, bearer("qits_tok_contract-qits-projects")).Capacity(ctx, systemleases.WorkspaceSlot)
				if err == nil && (c.Grantable <= 0 || c.Held < 1 || len(c.Targets) != 1 || c.Targets[0].Name != "lab" || c.Targets[0].Grantable != c.Grantable) {
					err = fmt.Errorf("the capacity read %+v", c)
				}
				return err
			}},
	)
}
