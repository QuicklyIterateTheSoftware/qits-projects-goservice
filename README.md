# qits-projects-goservice

qits-projects, rewritten in Go (epic qits-3369): the Java service's (`qits-projects-service`) API
without release requests and repositories. Release requests move to qits-release (epic qits-3367),
repositories to the githost (epic qits-3368); this service will call them over their APIs.

**Projects, work, ideas, pitches, dossiers, refinement rooms and agent configuration are served
(qits-3390, qits-3391, qits-3392, qits-3393, qits-3394).** The service starts, migrates its
databases and checks every caller's roles as the Java service does. The 9 project and guide routes,
the 22 work routes, the 22 routes of ideas, pitches and dossiers, the 22 refinement routes and the
15 agent configuration routes answer as Java does (the replay
of Java's golden masters checks it, see "Contracts"). Every other route answers 501 until the
feature that implements it lands.

It serves `projects-go.qits.<domain>` while the Java service keeps `projects.qits.<domain>`
(qits-3397 moves the name at the cutover).

## Routes

Every route of the Java service that stays in qits-projects, under the same path. `internal/api`
holds them as one table per Java controller, each route with the roles of its `@RolesAllowed` and
the feature that implements it.

| Routes | Count | Feature |
|---|---|---|
| `/projects/api/projects…` (without repositories), project events, `/guide` | 9 | qits-3390, served |
| `/work…`, `/projects/{project}/work…` | 22 | qits-3391, served |
| `/ideas…`, `/pitches…`, `/work/{qualifiedId}/dossier…`, `…/dossier-assets…` | 22 | qits-3392, served |
| refinement rooms, designs, prompt drafts and attachments, room events | 22 | qits-3393, served |
| `/agent-surfaces`, `/agent-mcp-catalog`, `/agent-capabilities`, `/agent-configuration`, the agent-config repository | 15 | qits-3394, served |
| `/projects/{id}/agent-container`, front desk, desk triggers, named agents, `/pins`, the desk daemon's sockets and proxy | 15 | qits-3395 |
| dispatch, agent waiting | 3 | qits-3396 |
| `GET /projects/q/health/ready`, `…/live`, `…/started`, `GET /projects/q/openapi` | | |

A route checks the caller first: no or an invalid bearer is 401, a token without one of the route's
roles 403, and the idp out of reach 503. Then a served route answers; any other answers 501,
`{"message": "Not implemented yet: qits-3391 brings this route.", "code": "NOT_IMPLEMENTED"}`.

Three routes also create or remove repositories: `createProject`, `deleteProject` and
`ensureAgentConfigRepository`. They stay here; the githost will do the repository part.

One route is registered loosely: `GET /work/{qualifiedId}/dossier-assets/{assetId}/content`
overlaps `GET /work/archetypes/{archetype}/schemas/{door}`. JAX-RS lets the literal segment win; Go's
ServeMux refuses the pair. So the first is registered with parameters for its later segments and
checks them itself (`Route.Loose`).

A seam stands in for a feature still to come. A pitch's agent is a named agent of the project:
named agents come with qits-3395, and until then `app.Deps.NamedAgents` knows none, so no caller
creates, changes or archives a pitch as its agent (an admin still reads and archives).

The repository writes are a third seam, `app.Deps.Repositories`, until qits-3396 calls the githost:
`internal/repostub` answers the wrapper row and a project's `qits-agent-config` row as created,
creating neither, and deletes nothing. Each call logs a warning.

## Refinement rooms

`internal/refinement` (Java's `refinementhost` and the refinement controllers). A room belongs to
one REPORTED epic or ticket, holds its designs, prompt draft and images, and is a session of the
project's front desk. Java's limits stay: 4 rooms wanted at once per project (409
`REFINEMENT_SESSIONS_FULL`), 4 hours of idle before a room is no longer wanted, a design of at most
4 194 304 bytes, an image or a draft of at most 2 097 152. An image must be PNG or JPEG by its
bytes.

- **The desk is qits-3395's.** Until it lands, a room's `deskStatus` is a stand-in (QUEUED when the
  project's desk is ALWAYS_ON or a room is wanted, else STOPPED), nothing is pushed to a desk, and
  `ensure-container` answers a fresh `technicalProcessId` that is stored nowhere.
- **Each room has its own qits-idp token** (`internal/idptokens`, `app.Deps.Tokens`): kind
  `refinement`, the room id as context, claims `project` and `entity`, no git refs. It is minted at
  open and revoked at discard. Without a client secret nothing is minted and each try logs a warning.
  At start and every hour, the reconcile revokes the refinement tokens no room holds (older than 5
  minutes) and mints those missing, and the sweep discards rooms whose item is gone. No answer, log
  or event carries a token value.
- **The work APIs discard rooms through `app.Deps.Refinements`**: the status move to a resolved
  status and the delete. The batch transition and PUT do not, as in Java.
- **An epic's dossier inlines figures** from its room through `app.Deps.Figures`.
- **Events.** Each debounced room hint (session, chat, draft, images, designs) and each open and
  discard publish `RefinementRoomChanged`, off the request.

The tables (`V0008__refinement.sql`) keep Java's ids, columns and timestamps. The import copies
the rows as they are, then moves the identity sequence of `refinement.id` past the highest id. The
token columns hold a live credential: copy them, never log them.

## Agent configuration

The surfaces, the MCP catalog, its credentials and the harness capabilities live in
`internal/agentconfig`; the shipped surface and guide texts in `internal/agentdefaults/texts`,
extracted from the Java classes `AgentSurfaceDefaults` and `DevelopmentGuideDefaults` (a test pins
each text's checksum and their count). At every start the service writes each shipped surface and
guide part it lacks and rolls an unedited shipped prompt forward to the current text, as Java does.
The guide reads its parts and each holder's brief from these surfaces.

A credential's value is read in one place: the agent configuration document
(`GET /agent-configuration`), which carries it as `headerValue` to every role Java admits there,
`qits:agent` included. No other answer, log line, revision snapshot, event or error carries it.

## Who may do what

- **A caller proves itself with an idp bearer** (`Authorization: Bearer`), checked by
  qits-integrations-golib `auth`.
- **Each route admits the roles its Java controller names**: the method's `@RolesAllowed`, else the
  class's. The raw routes admit what their Java classes check: the control socket `qits:system`
  and `qits:agent`; the container proxy `qits:admin`, `qits:admin-agent` and `qits:desk-admin`;
  the dial-back any valid bearer (its nonce and the desk's token subject are checked by the route).
- **`qits:system` may use every API** (owner ruling, qits-3092).
- What a role alone cannot say (the desk only its own project, an agent only its own project's
  socket) comes with each route's feature.

## Configuration

| Variable | Meaning |
|---|---|
| `QITS_RESOURCE_DB_*` | Required. The service's own database. |
| `QITS_RESOURCE_EVENTSTREAM_*` | Required. The eventstream outbox's database. |
| `QITS_RESOURCE_IDP_URL`, `_CLIENT_ID`, `_CLIENT_SECRET` | Required (the URL, or `QITS_DOMAIN`). The service's idp client; it also gets the service's own token. |
| `QITS_HTTP_ADDR` | Where it listens. Default `:8080`. |
| `QITS_PROJECTS_DB_RETRY_DEADLINE` | How long a database call waits out a database that is not there yet. Default `15s`; `15S` and `PT15S` work too. |
| `QITS_TELEMETRY_ENDPOINT` | Where telemetry goes. Without it (and without `QITS_DOMAIN`) the service exports nothing. |

A missing required setting stops the start, with an error that names it. There is no flag that
lets the service start without them.

Events name the publisher `qits-projects-goservice`, fixed, so they can be told from the Java
service's.

One fresh database. The Java service has two (`qits_projects`, `qits_epics`); nothing of them is
reused. Their data is imported once at the cutover (qits-3397).

## Building and tests

    go vet ./... && go test ./...

- No test skips (owner ruling): a test runs or fails. The tests that need Postgres start an
  embedded one per package with qits-integrations-golib's `pgtest`. They need `QITS_DOMAIN` and
  go's credential for qits-mirror (`GOAUTH`, unset means netrc); see `pgtest` in
  qits-integrations-golib's README.
- `internal/api` tests every route of the table alone: no bearer 401, a wrong role 403, each named
  role and `qits:system` 501. It also checks that no release-request or repository route is here.
- `run_test.go` tests the start: it refuses without each required setting, and serves and stops.
- The schema is `migrations/V<NNNN>__<name>.sql`, applied at start. Never edit an applied
  migration.
- The contract tests link libpact_ffi (CGO); see qits-integrations-golib's README.

## Contracts

Declared in `.config/qits/release.yml` and checked by qits-integrations-golib's `contracts` package
from `internal/contracts`. Declared so far:

- **This service's own pacts.** The idp calls of `auth` and the publish of `eventstream` are the
  libraries'. The tokens API of qits-idp (`internal/idptokens`) has its own pact, written from
  qits-idp's Go golden masters. The githost and workspaces reads have no Go golden masters yet, so
  they stay behind their seams with no pact. `TestOwnPacts` writes `pacts/`;
  `TestEveryCallHasAPact` fails on a call no pact covers.
- **The OpenAPI document**, `docs/planned/openapi.yml`: the Java document without the release and
  repository operations. Operations Java leaves unnamed take the name of their Java golden
  masters. Served at `/projects/q/openapi`. `TestOpenAPI` holds it to the routes. It is not
  `docs/openapi.yml` yet, because qits-ci's golden-master coverage gate (qits-1940) refuses a
  release whose `docs/openapi.yml` has an operation with no golden master.

Checked, not declared yet:

- **The Java golden masters** of the served operations. `TestGoldenMasters` (`golden_test.go`)
  replays each recorded interaction of an operation in its list `replayed`: the request, as the
  recorded caller (the person `dev` with `qits:admin` and `qits:system`), in its provider state
  (`states_test.go`, seeded through this service's APIs as the Java state seeds it). It freezes the
  answer as the Java recorder's Freezer does, compares it exactly, key order included, and
  compares the published event names. The golden masters come from the Go module
  `qits-projects-golden-masters`. Interactions of other operations are skipped by design and
  counted in the log. Add an operation to `replayed` when its route is served.

The features of epic qits-3369 add the rest as their routes answer: the consumers' pacts
(`provider: qits-projects-service`), the golden masters in `.config/qits/release.yml`,
`docs/openapi.yml` and its `@apidocs` artifact. The consumers' pacts need qits-integrations-golib
to verify only the interactions of served operations (`contracts.Verify` has no such filter yet).

Rewrite the pacts with `QITS_GOLDEN_UPDATE=true go test ./internal/contracts/`, and review the diff.

## Every Java route, and where it goes

"here" is this service, with the feature that implements the route. "mixed" routes stay here but
also touch repositories.

| Java controller | Method | Path | operationId | Roles | Where |
|---|---|---|---|---|---|
| AgentCapabilityController | GET | `/projects/api/agent-capabilities` | getAgentCapabilities | admin, admin-agent, desk-admin, system, agent | here, qits-3394 |
| AgentCapabilityController | PUT | `/projects/api/agent-capabilities` | reportAgentCapabilities | admin, admin-agent, desk-admin, system | here, qits-3394 |
| AgentConfigurationController | GET | `/projects/api/agent-configuration` | getAgentConfiguration | admin, admin-agent, desk-admin, system, agent | here, qits-3394 |
| AgentContainerController | POST | `/projects/api/projects/{projectId}/agent-container/ensure` | ensureFrontDesk | admin, admin-agent, desk-admin | here, qits-3395 |
| AgentContainerController | POST | `/projects/api/projects/{projectId}/agent-container/stop` | stopFrontDesk | admin, admin-agent, desk-admin | here, qits-3395 |
| AgentContainerController | GET | `/projects/api/projects/{projectId}/agent-container` | getFrontDesk | admin, admin-agent, desk-admin, agent | here, qits-3395 |
| AgentContainerController | DELETE | `/projects/api/projects/{projectId}/agent-container` | deleteFrontDesk | admin, admin-agent, desk-admin | here, qits-3395 |
| AgentMcpCatalogController | GET | `/projects/api/agent-mcp-catalog` | listAgentMcpCatalog | admin, admin-agent, desk-admin, agent | here, qits-3394 |
| AgentMcpCatalogController | GET | `/projects/api/agent-mcp-catalog/credentials` | listAgentMcpCredentials | admin, admin-agent, desk-admin, agent | here, qits-3394 |
| AgentMcpCatalogController | PUT | `/projects/api/agent-mcp-catalog/credentials/{key}` | setAgentMcpCredential | admin, admin-agent | here, qits-3394 |
| AgentMcpCatalogController | DELETE | `/projects/api/agent-mcp-catalog/credentials/{key}` | deleteAgentMcpCredential | admin, admin-agent | here, qits-3394 |
| AgentMcpCatalogController | GET | `/projects/api/agent-mcp-catalog/{key}` | getAgentMcpCatalogEntry | admin, admin-agent, desk-admin, agent | here, qits-3394 |
| AgentMcpCatalogController | PUT | `/projects/api/agent-mcp-catalog/{key}` | saveAgentMcpCatalogEntry | admin, admin-agent | here, qits-3394 |
| AgentMcpCatalogController | DELETE | `/projects/api/agent-mcp-catalog/{key}` | deleteAgentMcpCatalogEntry | admin, admin-agent | here, qits-3394 |
| AgentSurfaceConfigurationController | GET | `/projects/api/agent-surfaces` | listAgentSurfaces | admin, admin-agent, desk-admin, agent | here, qits-3394 |
| AgentSurfaceConfigurationController | GET | `/projects/api/agent-surfaces/{surface}` | getAgentSurface | admin, admin-agent, desk-admin, agent | here, qits-3394 |
| AgentSurfaceConfigurationController | PUT | `/projects/api/agent-surfaces/{surface}` | updateAgentSurface | admin, admin-agent, desk-admin | here, qits-3394 |
| AgentSurfaceConfigurationController | GET | `/projects/api/agent-surfaces/{surface}/revisions` | listAgentSurfaceRevisions | admin, admin-agent, desk-admin, agent | here, qits-3394 |
| BranchDeliveriesController | GET | `/projects/api/branch-deliveries` | getBranchDeliveries | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| DevelopmentGuideController | GET | `/projects/api/guide` | getDevelopmentGuide | admin, admin-agent, desk-admin, desk, agent | here, qits-3390 |
| DevelopmentGuideController | GET | `/projects/api/guide/variants` | listDevelopmentGuideVariants | admin, admin-agent, desk-admin, desk, agent | here, qits-3390 |
| GcController | POST | `/projects/api/gc/tags` | collectTags | admin, admin-agent, system | githost (qits-3368) |
| PinsController | GET | `/projects/api/pins` | listLaunchPins | admin, admin-agent, desk-admin, system, agent | here, qits-3395 |
| PitchController | GET | `/projects/api/pitches` | listPitches | admin, admin-agent, desk-admin, desk, agent, system | here, qits-3392 |
| PitchController | GET | `/projects/api/pitches/{id}` | getPitch | admin, admin-agent, desk-admin, desk, agent, system | here, qits-3392 |
| PitchController | GET | `/projects/api/pitches/{id}/versions/{number}` | getPitchVersion | admin, admin-agent, desk-admin, desk, agent, system | here, qits-3392 |
| PitchController | POST | `/projects/api/pitches` | createPitch | admin, admin-agent, desk-admin, desk, agent, system | here, qits-3392 |
| PitchController | POST | `/projects/api/pitches/{id}/versions` | addPitchVersion | admin, admin-agent, desk-admin, desk, agent, system | here, qits-3392 |
| PitchController | POST | `/projects/api/pitches/{id}/archive` | archivePitch | admin, admin-agent, desk-admin, desk, agent, system | here, qits-3392 |
| ProjectAgentsController | GET | `/projects/api/projects/{projectId}/agents` | listAgents | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectAgentsController | POST | `/projects/api/projects/{projectId}/agents/{name}/prompt` | promptAgent | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectAgentsController | POST | `/projects/api/projects/{projectId}/agents/{name}/start` | startAgent | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectAgentsController | GET | `/projects/api/projects/{projectId}/agents/{name}/last-answer` | getAgentLastAnswer | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectController | POST | `/projects/api/projects` | createProject | admin, admin-agent | here, qits-3390, mixed |
| ProjectController | GET | `/projects/api/projects/{id}` | getProject | admin, admin-agent, desk-admin, agent | here, qits-3390 |
| ProjectController | GET | `/projects/api/projects` | listProjects | admin, admin-agent, desk-admin, system, agent | here, qits-3390 |
| ProjectController | PUT | `/projects/api/projects/{id}` | updateProject | admin, admin-agent, desk-admin, desk | here, qits-3390 |
| ProjectController | POST | `/projects/api/projects/{projectId}/reconcile` | reconcileProject | admin, admin-agent, desk-admin, desk | here, qits-3390 |
| ProjectController | DELETE | `/projects/api/projects/{id}` | deleteProject | admin, admin-agent | here, qits-3390, mixed |
| ProjectController | GET | `/projects/api/projects/{projectId}/repositories` | listProjectRepositories | admin, admin-agent, desk-admin, system, agent | githost (qits-3368) |
| ProjectController | GET | `/projects/api/projects/{projectId}/repositories/by-name/{repoName}` | resolveRepositoryName | system, agent | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories` | createProjectRepository | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/agent-config-repository` | ensureAgentConfigRepository | admin, admin-agent, desk-admin, agent | here, qits-3394, mixed |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories/adopt` | adoptRepository | system | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories/backup-sync` | backupSyncProject | admin, admin-agent | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories/reconcile` | reconcileProjectRepositories | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| ProjectDeskTriggersController | GET | `/projects/api/projects/{projectId}/desk-triggers` | listDeskTriggerMessages | admin, admin-agent, desk-admin, system, agent | here, qits-3395 |
| ProjectEventsController | GET | `/projects/api/projects/{projectId}/events` | streamProjectEvents | admin, admin-agent, desk-admin, agent | here, qits-3390 |
| ProjectFrontDeskController | POST | `/projects/api/projects/{projectId}/front-desk/prompt` | promptFrontDesk | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectFrontDeskController | GET | `/projects/api/projects/{projectId}/front-desk/last-answer` | getFrontDeskLastAnswer | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectRefinementsController | GET | `/projects/api/projects/{projectId}/refinements` | listProjectRefinements | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| ProjectReleaseRequestsController | GET | `/projects/api/projects/{projectId}/release-requests` | listProjectReleaseRequests | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ProjectReleaseRequestsController | GET | `/projects/api/projects/{projectId}/release-requests/{ref}` | getProjectReleaseRequest | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ProjectWorkWorkspacesController | GET | `/projects/api/projects/{project}/work/workspaces` | listProjectWorkWorkspaces | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| RefinementController | GET | `/projects/api/refinements/{id}` | getRefinement | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementController | POST | `/projects/api/refinements/{id}/ensure` | ensureRefinementSession | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementController | POST | `/projects/api/refinements/{id}/stop` | stopRefinementSession | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementController | POST | `/projects/api/refinements/{id}/ensure-container` | ensureRefinementContainer | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementController | POST | `/projects/api/refinements/{id}/discard` | discardRefinement | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementDesignController | GET | `/projects/api/refinements/{id}/designs` | listRefinementDesigns | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementDesignController | POST | `/projects/api/refinements/{id}/designs` | addRefinementDesign | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementDesignController | GET | `/projects/api/refinements/{id}/designs/{designId}` | getRefinementDesign | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementDesignController | PUT | `/projects/api/refinements/{id}/designs/{designId}` | updateRefinementDesign | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementDesignController | DELETE | `/projects/api/refinements/{id}/designs/{designId}` | deleteRefinementDesign | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementEventsController | GET | `/projects/api/refinements/{id}/events` | streamRefinementEvents | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementPromptAttachmentController | GET | `/projects/api/refinements/{id}/prompt-attachments` | listRefinementPromptAttachments | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementPromptAttachmentController | POST | `/projects/api/refinements/{id}/prompt-attachments` | addRefinementPromptAttachment | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementPromptAttachmentController | PUT | `/projects/api/refinements/{id}/prompt-attachments/{attachmentId}` | replaceRefinementPromptAttachment | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementPromptAttachmentController | GET | `/projects/api/refinements/{id}/prompt-attachments/{attachmentId}/content` | getRefinementPromptAttachmentContent | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementPromptAttachmentController | DELETE | `/projects/api/refinements/{id}/prompt-attachments/{attachmentId}` | deleteRefinementPromptAttachment | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementPromptDraftController | GET | `/projects/api/refinements/{id}/prompt-draft` | getRefinementPromptDraft | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| RefinementPromptDraftController | PUT | `/projects/api/refinements/{id}/prompt-draft` | saveRefinementPromptDraft | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| RefinementPromptDraftController | DELETE | `/projects/api/refinements/{id}/prompt-draft` | deleteRefinementPromptDraft | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests` | createReleaseRequest | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/sources` | addReleaseRequestSource | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/sources/priority` | setReleaseSourcePriority | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/sources/move` | moveReleaseRequestSource | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/withdraw` | withdrawReleaseRequest | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | PUT | `/projects/api/repositories/{repoId}/release-requests/{requestId}/deploy-hold` | setReleaseRequestDeployHold | admin, admin-agent, desk-admin, desk, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/approve` | approveReleaseRequest | admin, admin-agent, desk-admin, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/decline` | declineReleaseRequest | admin, admin-agent, desk-admin, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/approval-eligibility` | getReleaseRequestApprovalEligibility | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/approvals` | listReleaseRequestApprovals | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests` | listRepositoryReleaseRequests | admin, admin-agent, desk-admin, system, agent, ci-run | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}` | getReleaseRequest | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/commits` | listReleaseRequestCommits | admin, admin-agent, desk-admin, system, agent, ci-run | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/changes` | listReleaseRequestChanges | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/dependency-changes` | listReleaseRequestDependencyChanges | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/changes/diff` | getReleaseRequestChangeDiff | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/changes/submodule` | getReleaseRequestSubmoduleChanges | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/changes/submodule/diff` | getReleaseRequestSubmoduleChangeDiff | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | GET | `/projects/api/repositories/{repoId}/release-requests/{requestId}/artifacts` | getReleaseRequestArtifacts | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/pipeline/{phase}/rerun` | rerunReleasePipelinePhase | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/automations/{kind}/runs` | rerunReleaseRequestAutomation | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/automations/waivers` | waiveReleaseRequestAutomations | admin, admin-agent, desk-admin, desk | qits-release (qits-3367) |
| ReleaseRequestController | POST | `/projects/api/repositories/{repoId}/release-requests/{requestId}/upstream-overrides` | overrideReleaseRequestUpstream | admin, admin-agent, desk-admin, desk | qits-release (qits-3367) |
| RepositoryController | GET | `/projects/api/repositories` | listRepositories | admin, admin-agent, desk-admin, system, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}` | getRepository | admin, admin-agent, desk-admin, system, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/branches` | listRepositoryBranches | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/commits` | listBranchCommits | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/commits/{commitHash}/changes` | listCommitChanges | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/commits/{commitHash}/diff` | getCommitFileDiff | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/commit-subjects` | measureCommitSubjects | admin, admin-agent, desk-admin, agent, system | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/commits/{commitHash}/builds` | listCommitBuilds | admin, admin-agent, desk-admin, system, agent | githost (qits-3368) |
| RepositoryController | DELETE | `/projects/api/repositories/{repoId}/branches` | deleteRepositoryBranch | admin, admin-agent | githost (qits-3368) |
| RepositoryController | DELETE | `/projects/api/repositories/{repoId}` | deleteRepository | admin, admin-agent | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/pull` | pullRepository | admin, admin-agent | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/push` | pushRepository | admin, admin-agent | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/sync` | syncRepository | admin, admin-agent | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/backup-sync` | backupSyncRepository | admin, admin-agent | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/backup-reset` | backupResetRepository | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/backup-resets` | listRepositoryBackupResets | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/sync-status` | getRepositorySyncStatus | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | GET | `/projects/api/repositories/{repoId}/active-process` | getRepositoryActiveProcess | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| RepositoryController | PATCH | `/projects/api/repositories/{repoId}` | renameRepository | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| RepositoryController | PUT | `/projects/api/repositories/{repoId}/main-branch` | setRepositoryMainBranch | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/archive` | archiveRepository | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| RepositoryController | POST | `/projects/api/repositories/{repoId}/unarchive` | unarchiveRepository | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| TechnicalProcessEventsController | GET | `/projects/api/technical-processes/{id}/events` | streamTechnicalProcessEvents | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| WorkAgentWaitingController | POST | `/projects/api/work/{qualifiedId}/agent-waiting` | reportWorkAgentWaiting | system | here, qits-3396 |
| WorkDispatchController | POST | `/projects/api/work/{qualifiedId}/dispatch` | dispatchWork | admin, admin-agent, desk-admin, desk | here, qits-3396 |
| WorkDispatchController | GET | `/projects/api/work/{qualifiedId}/dispatch` | getWorkDispatch | admin, admin-agent, desk-admin, agent | here, qits-3396 |
| WorkRefinementController | POST | `/projects/api/work/{qualifiedId}/refinement` | startWorkRefinement | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| WorkRefinementController | GET | `/projects/api/work/{qualifiedId}/refinement` | getWorkRefinement | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| WorkWorkspacesController | GET | `/projects/api/work/{qualifiedId}/workspaces` | listWorkWorkspaces | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WrapperClosingsController | GET | `/projects/api/projects/{project}/wrapper-closings` | listWrapperClosings | admin, admin-agent, desk-admin, system, agent | qits-release (qits-3367) |
| IdeaController | GET | `/projects/api/ideas` | listIdeas | admin, admin-agent, desk-admin, agent, system | here, qits-3392 |
| IdeaController | GET | `/projects/api/ideas/{id}` | getIdea | admin, admin-agent, desk-admin, agent, system | here, qits-3392 |
| IdeaController | POST | `/projects/api/ideas` | createIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | PATCH | `/projects/api/ideas/{id}` | patchIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | PUT | `/projects/api/ideas/{id}/priority` | reprioritizeIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | POST | `/projects/api/ideas/{id}/archive` | archiveIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | POST | `/projects/api/ideas/{id}/unarchive` | unarchiveIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| ProjectWorkController | GET | `/projects/api/projects/{project}/work` | listProjectWork | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| ProjectWorkController | GET | `/projects/api/projects/{project}/work/briefs` | listProjectWorkBriefs | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkArchetypesController | GET | `/projects/api/work/archetypes` | listWorkArchetypes | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkArchetypesController | GET | `/projects/api/work/archetypes/{archetype}/schemas/{door}` | getWorkArchetypeSchema | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkAuditController | GET | `/projects/api/work/{qualifiedId}/audit` | getWorkAudit | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkChildrenController | GET | `/projects/api/work/{qualifiedId}/children` | listWorkChildren | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkChildrenController | POST | `/projects/api/work/{qualifiedId}/children` | createWorkChild | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkCommentController | GET | `/projects/api/work/{qualifiedId}/comments` | listWorkComments | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkCommentController | POST | `/projects/api/work/{qualifiedId}/comments` | addWorkComment | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkCommentController | PATCH | `/projects/api/work/{qualifiedId}/comments/{commentId}` | editWorkComment | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkCommentController | DELETE | `/projects/api/work/{qualifiedId}/comments/{commentId}` | deleteWorkComment | admin, admin-agent, desk-admin, desk | here, qits-3391 |
| WorkController | GET | `/projects/api/work/{qualifiedId}` | getWork | admin, admin-agent, desk-admin, agent, system, ci-run | here, qits-3391 |
| WorkController | POST | `/projects/api/work` | createWork | admin, admin-agent, desk-admin, agent, system, desk | here, qits-3391 |
| WorkController | PUT | `/projects/api/work/{qualifiedId}` | putWork | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkController | PATCH | `/projects/api/work/{qualifiedId}` | patchWork | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkController | PUT | `/projects/api/work/{qualifiedId}/priority` | reprioritizeWork | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkController | POST | `/projects/api/work/transition` | transitionWork | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkController | POST | `/projects/api/work/{qualifiedId}/status` | setWorkStatus | admin, admin-agent, desk-admin, agent, system, desk | here, qits-3391 |
| WorkController | POST | `/projects/api/work/{qualifiedId}/blocked` | setWorkBlocked | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkController | DELETE | `/projects/api/work/{qualifiedId}` | deleteWork | admin, admin-agent, desk-admin, agent, desk | here, qits-3391 |
| WorkDossierAssetController | POST | `/projects/api/work/{qualifiedId}/dossier-assets` | inlineWorkDossierAsset | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierAssetController | GET | `/projects/api/work/{qualifiedId}/dossier-assets` | listWorkDossierAssets | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierAssetController | GET | `/projects/api/work/{qualifiedId}/dossier-assets/{assetId}/content` | getWorkDossierAssetContent | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierController | GET | `/projects/api/work/{qualifiedId}/dossier` | listWorkDossier | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierController | POST | `/projects/api/work/{qualifiedId}/dossier` | createWorkDossierPage | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierController | GET | `/projects/api/work/{qualifiedId}/dossier/{page}` | getWorkDossierPage | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierController | PUT | `/projects/api/work/{qualifiedId}/dossier/{page}` | putWorkDossierPage | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierController | POST | `/projects/api/work/{qualifiedId}/dossier/{page}/move` | moveWorkDossierPage | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| WorkDossierController | DELETE | `/projects/api/work/{qualifiedId}/dossier/{page}` | deleteWorkDossierPage | admin, admin-agent, desk-admin, agent | here, qits-3392 |
| AgentControlSocket | WS | `/projects/daemon/{projectId}` |  | system, agent | here, qits-3395 |
| DaemonStreamRoute | any | `/projects/daemon/stream/{nonce}` |  | any valid bearer, nonce | here, qits-3395 |
| ContainerProxyRoute | any | `/projects/container/{projectId}/…` |  | system, admin, admin-agent, desk-admin | here, qits-3395 |
| RemoteLoginTerminalSocket | WS | `/projects/api/repositories/{repoId}/remote-login` |  | admin, admin-agent | githost (qits-3368) |
