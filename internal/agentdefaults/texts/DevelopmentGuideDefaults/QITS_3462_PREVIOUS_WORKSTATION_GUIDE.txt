# Development guide: workstation

How to develop on the qits platform from your own machine. Inside the platform, run
`qits help guide` there: agents get their own variant.

## Sign in

1. `qits login` signs you in through the browser. The session is stored in
   `~/.config/qits/t.json`.
2. Keep `qits session-daemon` running (the CLI's README has a systemd user unit). It keeps
   the session fresh, and the registry logins below.
3. `qits git-login` lets Git push to the platform's git host. Git gets its token from
   `qits git-credential`; do not store one by hand.

## Registries for npm, Maven and Docker

`qits registry-login --configure` writes a login for the platform's registries into blocks of
`~/.npmrc` and `~/.m2/settings.xml` that the CLI owns. The rest of each file stays as it is.

- Run it with `--dry-run` first: it prints the changes as a redacted diff and writes nothing.
- `--remove-stale` also drops old `*.dev.localhost` registries and duplicate entries.
- From then on `qits session-daemon` writes each new token into the blocks.
- Never write a registry token by hand.
- `--configure` also points Docker at the CLI for the platform registry: it adds
  `"credHelpers": {"registry.qits.<domain>": "qits"}` to `~/.docker/config.json` (or
  `$DOCKER_CONFIG/config.json`) and writes the `docker-credential-qits` script beside `qits`
  (the installer writes it too).
- Docker then gets the session's token from `qits docker-credential` each time it pulls; no
  token is written for Docker, so do not `docker login` to the platform registry.
- `qits network-access up` pulls its companion image this way.

## Build

- Maven resolves through the mirror `qits-maven-host` for the repository `qits-maven`
  (`https://registry.qits.<domain>/artifacts/maven/maven`). With the blocks in place,
  `./mvnw verify` resolves what CI resolves.
- npm reads its registries from `~/.npmrc`: `npm ci` needs nothing else.
- Run the tests your change affects, not the whole suite: the release request runs it.
- Quarkus tests: pass `-Dquarkus.http.test-port=0`, so a test does not take a fixed port.

## Go repositories

- A module path starts with `qits.<domain>/`, for example
  `qits.<domain>/qits-integrations-golib`. `<domain>` is the platform's domain
  (`QITS_DOMAIN`). A `.config/qits/` declaration names the module without it; the platform
  adds it.
- `qits registry-login --configure` also sets up Go: it writes `GOPROXY` (the platform's
  artifacts, then its mirror) and `GONOSUMDB` for `qits.<domain>`. Modules never come from
  proxy.golang.org directly.
- Build and test each module the way CI does:
  `go vet ./...`, then
  `gotestsum --junitfile .qits-reports/go-<module>.xml -- -coverprofile=.qits-reports/go-cover.out ./...`.
  CI reads `.qits-reports/go-*.xml` as test results and `go-cover.out` (another module:
  `go-cover-<module>.out`) as coverage. The root module's results are `go-root.xml`.
- `.config/qits/release.yml` names `archetype: go-service` or `archetype: go-library`.
- A library has the role `golib`: `<component>[-<modifier>]-golib`, for example
  qits-integrations-golib. A Go service is `-goservice` where a Java one exists beside it.
  A library publishes only when it changed.
- Versions: calver `2026.1204.81632` is Go version `v0.20261204.81632`. Pad month and day,
  not the time.
- Pacts use pact-go (CGO, libpact_ffi). pact-go writes no verification report;
  `contracts.Verify` writes `.qits-reports/pact-verification/go-<provider>.json`.
- Contracts: a Go service declares them in `.config/qits/release.yml` (`contracts:`, as a
  Java service does) and calls the qits-integrations-golib `contracts` package from one
  test package. It writes no contract code of its own. The package verifies the pacts the
  consumers published (`contracts.provider` names the provider a service stands in for),
  writes the service's own pacts to `pacts/`, fails the build on an outbound call with no
  pact, replays `golden-masters/`, and holds `docs/openapi.yml` to the routes. The
  qits-integrations-golib README says how to adopt it. Rewrite golden masters and pacts with
  `QITS_GOLDEN_UPDATE=true`.
- Dependency bumps move internal `qits.<domain>/` modules only, never third-party ones.

## Go services on Postgres

A Go service that uses Postgres uses sqlc on pgx. No ORM.

- Write the queries as SQL files and generate typed Go from them with `sqlc generate`.
  `sqlc.yaml` sets `engine: postgresql` and `sql_package: pgx/v5`.
- The schema is the service's own migrations, the files the qits-integrations-golib
  migrator applies. Name them with four digits, `V0001__<name>.sql`, and point `schema` at
  their folder: sqlc reads a folder in name order, and the padding keeps that the version
  order.
- Commit the generated code. CI fails when it is stale: run `sqlc generate` again.
- The CI image and the workspace image carry `sqlc`.

## Ask the delivery desk

Each project has a delivery desk, an agent that keeps its work moving. To ask it for
something (an approval, an action your credential cannot do, a decision), comment on the work
item with a comment that starts with `@desk` and says exactly what you need. This works from a
workstation too, for example from your own Claude Code session. Then wait for the outcome
on your branch (`qits wait branch <branch> --until live`) or on the item's final state,
never on a request id or a fold.

A person or an admin can also talk to the desk directly:
`qits projects desk prompt --project <project> "<text>"`, then
`qits projects desk answer --project <project>` for its answer.

## Ship a change

1. Commit on a branch. Name the work in the subject: `term(<project>-<n>): message`, for
   example `feat(qits-1337): refuse malformed commit subjects`.
2. Push it to the platform's git host, under `refs/heads/external/`:
   `git push https://githost.qits.<domain>/git/<project>/<repository> HEAD:refs/heads/external/<name>`.
   Never push to `main`, and never to a mirror such as GitHub: deploys come from the
   platform's git host only. A push releases nothing.
3. Ask for a release: `qits release-request create --project <project> --repository
   <repository> --branch external/<name>`. What it carries comes from the work item your
   branch names; when a request is open for the repository, `create` joins it. An older CLI
   that still asks for `--summary` takes any text and ignores it.
4. Follow it: `qits release-request list --project <project>`. For a red build:
   `qits ci runs --project <project> --repository <repository> --release-request <id>`, then
   `qits ci report show <run id> --project <project> --repository <repository>`.
5. A request is done at FINALIZED: the tag is merged into `main`, and a service is deployed.
   Fix a REJECTED or CONFLICTED request with a new push to its branch; do not open a second.
6. Check the change on the running platform before you call it done.

Name everything by its full id: `qits-1178`, `qits-workspaces-service-rr-165`.