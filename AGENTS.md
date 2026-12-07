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
- **Contracts are the library's.** Declare them in `.config/qits/release.yml` and call
  qits-integrations-golib `contracts` from `internal/contracts`; keep no contract logic here. A new
  outbound call needs a pact row or a library kit (`TestEveryCallHasAPact`); a new route needs its
  operation in the OpenAPI document (`TestOpenAPI`).
- A Postgres query is SQL compiled by sqlc on pgx (the first feature with tables adds `sqlc.yaml`);
  commit the generated code.
- Never edit an applied migration; add `V<next>__<name>.sql`.
- The module path is `qits.<QITS_DOMAIN>/qits-projects-goservice`; the domain is never built into
  addresses, which come from the environment.
