package contracts_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	idpgoldenmasters "qits.wohlben.eu/qits-idp-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
)

// stateBearer is the bearer a state names, as the service's own token.
type stateBearer string

func (b stateBearer) Token(context.Context) (string, error) {
	return strings.TrimPrefix(string(b), "Bearer "), nil
}

// idpUsersPact is this service's call to qits-idp's list of users, from its golden masters.
func idpUsersPact(t *testing.T) contracts.ConsumerPact {
	idp := contracts.MustReadGoldenMasters(t, idpgoldenmasters.FS, "qits-idp-service")
	return idp.Pact(t, "qits-projects-goservice", nil,
		// The users a work item can be assigned to (qits-5034).
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "a person, listed by a service client calling with its bearer",
			OperationID: "listUserSubjects", Client: "internal/assignees.IdpUsers.Users",
			RequestHeaders: map[string]string{"Authorization": "{authorization}"},
			Consumes:       []string{"$[*].subject", "$[*].username"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				got, err := assignees.NewIdpUsers(base+"/idp", stateBearer(op.Params["authorization"])).Users(ctx)
				if err == nil && (len(got) != 1 || got[0].Subject != op.Params["userId"] || got[0].Username == "") {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
	)
}
