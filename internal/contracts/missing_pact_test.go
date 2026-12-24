package contracts_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	githostgoldenmasters "qits.wohlben.eu/qits-githost-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/releases"
	releasegoldenmasters "qits.wohlben.eu/qits-release-golden-masters"
)

// The call sites of the calls to the githost and to qits-release.
const (
	githostClient = "internal/githost.Client.do"
	releaseClient = "internal/releases.Client.do"
)

// githostPact binds the codes of the githost's 404s that decide: a project.yml
// that is missing, which resets the project's configuration to the defaults, a
// repository that is gone, and a project it does not know (qits-4626); the
// commit of each branch, which tells whether a released branch got new ones
// (qits-5068); and the project by its slug and the repository by its name
// (qits-4951). A row's id is bound where this service stores it or finds a
// stored one.
//
// The missing files are asked for by the repository's id: no recording has them
// by its name. The agent configuration's recording holds the project's id
// where this service sends its slug. Not bound, for want of a recording: the
// no-such-project of a slug; and a branch's ahead, which is null for main.
func githostPact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, githostgoldenmasters.FS, "qits-githost-goservice")
	client := func(base string) *githost.Client { return &githost.Client{BaseURL: base, HTTP: http.DefaultClient} }
	missing := func(state, rev string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: contracts.OnOperation("reconcileProject"), State: state,
			OperationID: "getRepositoryFile", Variant: state, Client: githostClient,
			Consumes: []string{"error"}, Exact: []string{"error"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				if _, err := client(base).File(ctx, "", op.Params["repositoryId"], op.Params[rev], op.Params["path"]); !errors.Is(err, githost.ErrNotFound) {
					return fmt.Errorf("the file does not read as missing: %v", err)
				}
				return nil
			}}
	}
	// The row of a repository the githost made: this service answers it.
	madeRow := []string{"name", "mainBranch", "archetype", "cloneUrl"}
	made := func(r githost.RepositoryRecord, err error) error {
		if err == nil && (r.Name == nil || r.CloneURL == nil) {
			err = fmt.Errorf("the new repository reads %+v", r)
		}
		return err
	}
	return gm.Pact(t, "qits-projects-goservice", nil,
		missing("a repository missing the requested path", "rev"),
		missing("a repository missing the requested commit", "sha"),
		contracts.GoldenRow{Trigger: contracts.OnOperation("reconcileProject"), State: "a repository with files on main, asked for by its name",
			OperationID: "getRepositoryFile", Client: githostClient, Consumes: []string{"binary", "content"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				content, err := client(base).File(ctx, op.Params["projectSlug"], op.Params["repoName"], op.Params["rev"], op.Params["path"])
				if err == nil && content == "" {
					err = errors.New("the file reads empty")
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a repository asked for by its name",
			OperationID: "listRepositoryBranches", Client: githostClient,
			Consumes: []string{"branches[].name", "branches[].sha"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				branches, err := client(base).ListBranches(ctx, op.Params["project"], op.Params["repository"])
				if err == nil && (len(branches) != 1 || branches[0].Name == "" || branches[0].Sha == "") {
					err = fmt.Errorf("the branches read %+v", branches)
				}
				return err
			}},
		// A repository the project's list does not hold, by the id this service
		// or qits-release has of it: whose it is, or that it is gone.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a project with repository rows",
			OperationID: "getRepositoryRecord", Client: githostClient,
			Consumes: []string{"repository.id", "repository.projectSlug", "repository.name"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				r, err := client(base).Repository(ctx, op.Params["repositoryId"])
				if err == nil && (r.ID != op.Params["repositoryId"] || r.ProjectSlug == "" || r.Name == nil) {
					err = fmt.Errorf("the repository reads %+v", r)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "no repository with the given id",
			OperationID: "getRepositoryRecord", Variant: "gone", Client: githostClient,
			Consumes: []string{"error"}, Exact: []string{"error"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				if _, err := client(base).Repository(ctx, op.Params["repositoryId"]); !errors.Is(err, githost.ErrNotFound) {
					return fmt.Errorf("the repository does not read as gone: %v", err)
				}
				return nil
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("reconcileProject"), State: "a project with a wrapper repository, asked for by its slug",
			OperationID: "listProjectRepositoryRecords", Client: githostClient,
			Consumes: []string{"repositories[].id", "repositories[].name", "repositories[].mainBranch", "repositories[].archetype"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				rows, err := client(base).ProjectRepositories(ctx, op.Params["projectSlug"])
				if err == nil && (rows[0].ID == "" || rows[0].Name == nil || rows[0].Archetype == nil) {
					err = fmt.Errorf("the repositories read %+v", rows)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("createProject"), State: "a new project",
			OperationID: "createProjectWrapperRepository", Client: githostClient, Consumes: madeRow,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				return made(client(base).CreateWrapper(ctx, op.Params["projectId"], op.Params["projectSlug"], ""))
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("ensureAgentConfigRepository"), State: "a project with a wrapper repository",
			OperationID: "ensureAgentConfigRepository", Client: githostClient, Consumes: madeRow,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				r, _, err := client(base).EnsureAgentConfig(ctx, op.Params["projectId"])
				return made(r, err)
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("deleteProject"), State: "a project with a wrapper repository",
			OperationID: "deleteProjectRepositories", Client: githostClient,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				return client(base).DeleteProjectRepositories(ctx, op.Params["projectId"], op.Params["projectSlug"])
			}},
		// The project goes when the githost knows neither it nor a repository of
		// it. The recording holds the first answer only, and by the project's id.
		contracts.GoldenRow{Trigger: contracts.OnOperation("deleteProject"), State: "no project with the given id",
			OperationID: "deleteProjectRepositories", Client: githostClient,
			Consumes: []string{"error"}, Exact: []string{"error"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: &http.Client{Transport: noRows{op.Params["projectId"]}}}
				return c.DeleteProjectRepositories(ctx, op.Params["projectId"], "contract")
			}})
}

// noRows answers every read with a project of no repositories, and sends the
// removal by the project's id, as it is recorded, not by its slug.
type noRows struct{ projectID string }

func (n noRows) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
			Body: io.NopCloser(strings.NewReader(`{"repositories":[]}`))}, nil
	}
	r = r.Clone(r.Context())
	r.URL.Path = "/githost/api/projects/" + n.projectID + "/repositories"
	return http.DefaultTransport.RoundTrip(r)
}

// releasePact binds the code of qits-release's 404 that makes a release
// request unknown, and so drops the desk's lines about it (qits-4626), the
// project's open requests that keep a ticket from DONE (qits-4802), and the
// readable names of the branch deliveries and the requests (qits-4870, qits-4922).
//
// The client also names the project of the branch deliveries it asks for. The
// kit cannot send a state's param the recording does not, so the row asks without
// one. Not bound, as the recordings hold none: a request's detail,
// approvalState and approvalRequirements, and a delivery's version.
func releasePact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, releasegoldenmasters.FS, "qits-release-service")
	return gm.Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "no release request with the given id",
			OperationID: "getProjectReleaseRequest", Client: releaseClient, Consumes: []string{"code"}, Exact: []string{"code"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, err := c.RequestState(ctx, op.Params["projectId"], op.Params["requestId"])
				if err == nil && r != nil {
					err = fmt.Errorf("the request reads %+v", r)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a project with steps running, next and waiting",
			OperationID: "listProjectReleaseRequests", Client: releaseClient,
			Consumes:  []string{"requests[].qualifiedId", "requests[].state", "requests[].sources[].name"},
			AnyLength: []string{"requests", "requests[].sources"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				// The pact's one source is main: its name stands for the item's branch.
				qid, _, err := c.OpenOfItem(ctx, op.Params["projectId"], "main")
				if err == nil && qid == "" {
					err = errors.New("the open request reads as none")
				}
				return err
			}},
		// The repository's name joins a delivery with the item's; its request says that
		// the branch is on its way.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a folded release request with two branches",
			OperationID: "getBranchDeliveries", Client: releaseClient,
			Consumes: []string{"deliveries[].repository", "deliveries[].step", "deliveries[].qualifiedId"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReleaseVerified(ctx, app.VerifiedItem{WrapperRepositoryID: op.Params["repoId"], WrapperBranch: op.Params["branch"],
					Repositories: map[string]string{op.Params["repoId"]: deliveredRepository}})
				if err == nil && (got.Failed || got.NothingToRelease || !strings.Contains(got.Sentence, op.Params["qualifiedId"])) {
					err = fmt.Errorf("the delivery reads %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a folded release request with two branches",
			OperationID: "getProjectReleaseRequest", Client: releaseClient, Variant: "a folded request",
			Consumes: []string{"request.qualifiedId", "request.state", "request.mergedSha"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, err := c.RequestState(ctx, op.Params["projectId"], op.Params["qualifiedId"])
				if err == nil && (r == nil || r.QualifiedID == "" || r.State == "" || r.MergedSha == "") {
					err = fmt.Errorf("the request reads %+v", r)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "a folded release request with two branches",
			OperationID: "listRepositoryReleaseRequests", Client: releaseClient,
			Consumes:  []string{"requests[].qualifiedId", "requests[].state", "requests[].sources[].name"},
			AnyLength: []string{"requests", "requests[].sources"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				qid, err := c.OpenCarrying(ctx, op.Params["repoId"], "main") // the pact's one source, as above
				if err == nil && qid == "" {
					err = errors.New("the open request reads as none")
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "a repository with a branch to release",
			OperationID: "createReleaseRequest", Client: releaseClient, Consumes: []string{"request.qualifiedId"},
			Body: []byte(`{"branch":"` + askedBranch + `","priority":"MEDIUM"}`), BodyType: "application/json",
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: &http.Client{Transport: nothingYet{}}}
				got, err := c.ReleaseVerified(ctx, app.VerifiedItem{Branches: []app.ItemBranch{{RepositoryID: op.Params["repoId"], Branch: askedBranch}}})
				if err == nil && (got.Failed || !strings.HasPrefix(got.Sentence, "Asked qits-release")) {
					err = fmt.Errorf("the ask reads %+v", got)
				}
				return err
			}})
}

// deliveredRepository is the name of the repository in the recorded delivery.
const deliveredRepository = "contract-suite-app"

// askedBranch is the branch the pact asks a release for.
const askedBranch = "ticket/qits-12"

// nothingYet answers the reads before an ask, that nothing carries the branch
// yet, and sends the ask itself.
type nothingYet struct{}

func (nothingYet) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		return http.DefaultTransport.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"deliveries":[],"requests":[]}`))}, nil
}
