package contracts_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	deploymentsgoldenmasters "qits.wohlben.eu/qits-deployments-goservice-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
)

// deploymentsPact is the read of the held deployments of every project, for
// the desk's opening message (qits-5515): the sweep sends it and getDeskOpening
// answers it. Not bound, as they are null in the
// recording: its variant, and of what it waits for the successor of the
// release request, the toggle and its value, and the detail.
func deploymentsPact(t *testing.T) contracts.ConsumerPact {
	return contracts.MustReadGoldenMasters(t, deploymentsgoldenmasters.FS, "qits-deployments-goservice").Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a held deployment request asked for with every held one",
			OperationID: "listDeploymentRequests", Client: "internal/deployments.Client.HeldDeployments",
			Consumes: []string{"deploymentRequests[].id", "deploymentRequests[].applicationName", "deploymentRequests[].version",
				"deploymentRequests[].environmentName", "deploymentRequests[].repositoryName", "deploymentRequests[].projectSlug",
				"deploymentRequests[].releaseRequestQualifiedId", "deploymentRequests[].createdAt",
				"deploymentRequests[].autoResolve.releaseRequest", "deploymentRequests[].autoResolve.state"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&deployments.Client{BaseURL: base, HTTP: http.DefaultClient}).HeldDeployments(ctx)
				if err == nil && (len(got) != 1 || got[0].ReleaseRequest == "" || got[0].Project == "" || got[0].AutoResolve == nil ||
					got[0].AutoResolve.ReleaseRequest == "" || got[0].AutoResolve.State == "") {
					err = fmt.Errorf("the held deployments read %+v", got)
				}
				return err
			}})
}
