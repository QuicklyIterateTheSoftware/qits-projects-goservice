# AGENTS.md: qits-projects-goservice

The Go qits-projects. README.md says what it does; this file is the rules for changing it.

## Build

    go vet ./... && go test ./...

No test skips: a test runs or fails. The Postgres tests start an embedded Postgres (pgtest, README.md
"Building and tests"); a test package that needs one calls `testkit.Main` from its `TestMain`.

## Rules

- **Behaviour follows the Java service** (`qits-projects-service`): routes, roles, status codes,
  refusals, event names and payloads. When it changes there, change it here.
- **No release requests and no repositories here.** They move to qits-release (epic qits-3367) and
  the githost (epic qits-3368). This service calls them over their APIs and events.
- **Roles are the route table's.** A route's roles are in `internal/api`, one table per Java
  controller. Implementing a route replaces its 501 handler; it never changes its roles unless the
  Java controller's change.
- **No open mode.** A missing setting stops the start (owner ruling): no bypass flag, not for dev
  and not for tests. Tests sign tokens with the fake idp in `internal/testkit`.
- **One fresh database.** Nothing of the Java databases is reused; their data is imported once at
  the cutover (qits-3397).
- **Golden masters are this service's contract.** It publishes its own (`golden-masters/`,
  qits-3398); the set started as the Java recordings. A new route adds its operation to `served`
  in `internal/contracts/golden_test.go` and to the index, and a seed for each provider state it
  names (`states_test.go`). An answer that changes on purpose is written again with
  `QITS_GOLDEN_UPDATE=true`; review the diff, since the consumers build their pacts from it.
- **Contracts are the library's.** Declare them in `.config/qits/release.yml` and call
  qits-integrations-golib `contracts` from `internal/contracts`; keep no contract logic here. One
  exception until the library can do it: `TestConsumerPacts` also verifies the pacts published for
  `contracts.former-providers`. A new outbound call needs a pact row or a library kit
  (`TestEveryCallHasAPact`); a new route needs its operation in the OpenAPI document
  (`TestOpenAPI`), with the roles it enforces (`TestRoles`). A rule finer than a role goes into the
  operation's 403.
- **A CLI command is `x-qits-action` on its operation** (qits-integrations-golib README, "actions").
  Write `docs/actions.lock.json` with `QITS_GOLDEN_UPDATE=true go test ./internal/contracts/ -run
  TestOpenAPI`; a release refuses a break of a command. `work create`, `transition` and `status` are
  written by hand in the CLI.
- **Shared rules have one home.** Which project a caller may write is `internal/access`; the work
  item or project a name resolves to is `internal/resolve`; Java's whitespace and one-line text
  rules are `internal/wording`. A feature package calls them and never copies them.
- **Desk and agent seams.** The workspace capacity is read through `app.Deps.Capacity` (qits-workspaces since qits-5341), an agent is told
  something through `app.Deps.Turns` and a project's own agents through `desk.Runner` (both qits-workspaces). Never add a timer that prompts a desk (owner
  ruling); that the keeper has an old conversation of the desk replaced at rest (qits-5513) is no notification. New acting event listeners go in `work.Listeners`.
- **Release requests are read through `app.ReleaseRequests`.** Never add release tables; a new
  release read is a method there, answered by qits-release.
- A Postgres query is SQL compiled by sqlc on pgx (the first feature with tables adds `sqlc.yaml`);
  commit the generated code.
- **A shipped agent text that changes keeps the one it had on main.** Add that one to its rollout in
  `internal/agentdefaults`, and the new one's line to `testdata/shipped.txt`. In a merge keep the texts
  and lines of both branches: each may be released on its own, and a stored text that no rollout knows
  is never replaced again (qits-5513).
- Never edit an applied migration; add `V<next>__<name>.sql`.
- The module path is `qits.<QITS_DOMAIN>/qits-projects-goservice`; the domain is never built into
  addresses, which come from the environment.
