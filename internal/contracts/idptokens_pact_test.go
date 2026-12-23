package contracts_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	idpgoldenmasters "qits.wohlben.eu/qits-idp-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
)

// idpTokensClient is the call site of the calls to qits-idp's tokens API.
const idpTokensClient = "internal/idptokens.Client.do"

// tokensOf is the client the state's Basic credential names, against base.
func tokensOf(base string, op contracts.Operation) (*idptokens.Client, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(op.Params["authorization"], "Basic "))
	id, secret, ok := strings.Cut(string(raw), ":")
	if err != nil || !ok {
		return nil, fmt.Errorf("the state's authorization is no Basic credential")
	}
	return idptokens.New(base+"/idp", id, secret), nil
}

// stateBearer is the bearer a state names, as the service's own token.
type stateBearer string

func (b stateBearer) Token(context.Context) (string, error) {
	return strings.TrimPrefix(string(b), "Bearer "), nil
}

// idpTokensPact is this service's calls to qits-idp's tokens API (a
// refinement room's token, qits-3393) and to its list of users, from its golden masters. The
// commission's body is the one this service sends: the recording's is the
// provider's fixture.
func idpTokensPact(t *testing.T) contracts.ConsumerPact {
	idp := contracts.MustReadGoldenMasters(t, idpgoldenmasters.FS, "qits-idp-service")
	auth := map[string]string{"Authorization": "{authorization}"}
	claims := map[string]string{"project": "00000000-0000-4000-8000-000000000001", "entity": "00000000-0000-4000-8000-000000000002"}
	body, err := json.Marshal(map[string]any{"contextKind": "refinement", "contextId": "1", "claims": claims, "gitRefs": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	reconcile := contracts.OnSchedule("refinement.Service.Reconcile")
	// consumes: a token that is gone is so by the 404's code (qits-4626).
	deleted := func(trigger contracts.Trigger, state, variant string, consumes ...string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: trigger, State: state, OperationID: "deleteToken", Variant: variant,
			Client: idpTokensClient, RequestHeaders: auth, Consumes: consumes, Exact: consumes,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c, err := tokensOf(base, op)
				if err == nil && !c.Delete(ctx, op.Params["tokenId"]) {
					err = fmt.Errorf("the token is not gone")
				}
				return err
			}}
	}
	return idp.Pact(t, "qits-projects-goservice", nil,
		// The users a work item can be assigned to (qits-5034).
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "a person, listed by a service client calling with its bearer",
			OperationID: "listUserSubjects", Client: "internal/assignees.IdpUsers.Users", RequestHeaders: auth,
			Consumes: []string{"$[*].subject", "$[*].username"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				got, err := assignees.NewIdpUsers(base+"/idp", stateBearer(op.Params["authorization"])).Users(ctx)
				if err == nil && (len(got) != 1 || got[0].Subject != op.Params["userId"] || got[0].Username == "") {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("startWorkRefinement"), State: "a service client with the system role",
			OperationID: "commissionToken", Client: idpTokensClient, RequestHeaders: auth, Body: body, BodyType: "application/json",
			Consumes: []string{"tokenId", "token", "subject"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c, err := tokensOf(base, op)
				if err != nil {
					return err
				}
				_, err = c.Commission(ctx, "refinement", "1", claims, nil)
				return err
			}},
		deleted(contracts.OnOperation("discardRefinement"), "a commissioned token", ""),
		deleted(contracts.OnOperation("discardRefinement"), "no commissioned token with the given id", "(gone)", "error"),
		contracts.GoldenRow{Trigger: reconcile, State: "a commissioned token", OperationID: "listTokens",
			Client: idpTokensClient, RequestHeaders: auth,
			Consumes: []string{"$[*].tokenId", "$[*].contextKind", "$[*].contextId", "$[*].createdAt"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c, err := tokensOf(base, op)
				if err != nil {
					return err
				}
				live, ok := c.List(ctx)
				if !ok || len(live) != 1 || live[0].TokenID != op.Params["tokenId"] {
					return fmt.Errorf("the listing reads %+v, %v", live, ok)
				}
				return nil
			}},
	)
}
