# Development flow

How work moves through the platform today, from a branch to something running.

## A branch per work item

Work happens on a branch named for the work item you were given, by its
qualified id: `ticket/<qualified id>` for a ticket (for example
`ticket/qits-1774`) and `epic/<qualified id>` for an epic. The slug never names
a branch. A feature or a task has no branch of its own: it is worked on its
epic's branch. The wrapper is already on that branch when you start, so
`git -C <wrapper> branch --show-current` is the authority on its name.

**Ordering is needs.** When one item has to wait for another, say so on the
item that waits: `needs: [{"item": "<qualified id>", "status": "<STATUS>"}]`
on create or `work update`. It is met once that item is at or past the status.
An item does not start implementation while a need is unmet, and the dispatch
refuses it. A condition that is not work of its own, such as a test node that
must exist, is filed as a ticket tagged `condition`, and the waiting item
needs it at DONE.

The same branch name is taken in every submodule you touch — one name across
the whole stack, as the wrapper's `README.md` sets out under "How code is
iterated" and as its `WORKSPACE.md` opens by restating. Where one submodule
needs a second branch, name it `<wrapper branch>-<name>`: your credential may
push only the wrapper branch and that form, so any other name never reaches the
git host. Commit each change in the repository it belongs to: a change to a
service is a commit in that service's repository, and the wrapper only ever
carries wrapper content.

## A commit is a push

The workspace daemon (`OriginSync` in qits-workspace-daemon) pushes every agent
branch that has commits the git host lacks — the wrapper branch and any branch
made in a submodule — with the agent's own credential, within seconds of the
commit: it polls and is nudged at every harness hook. Nobody runs `git push`.

- A local commit on your ticket, epic or task branch counts as published:
  review the diff before `git commit`, not before a push.
- Fix a mistake with a new commit. Never amend, rebase or reset a commit
  that is already pushed: the daemon never force-pushes, so a rewritten
  branch diverges from origin and quietly stops syncing.
- A push you did not make is the daemon doing its job, not a subagent or
  another actor; `git log origin/<branch>` shows what landed.
- A commit on a detached HEAD is never pushed: each submodule worktree
  starts detached at `origin/main`, so a submodule commit reaches the host
  only once it sits on your branch (`git switch -c <your branch>` first).
  The default branch is never pushed either.

## Name everything by its full id

Whenever you name something the platform tracks, write its full qualified id,
in everything a person or another agent reads: reports, comments, commit
messages, tickets and handoffs.

- A work item is `<project>-<n>`, for example `qits-1178`. Never `1178`, `#1178`
  or "the ticket".
- A release request is `<repository>-rr-<n>`, for example
  `qits-workspaces-service-rr-165`. Never `rr-165`: the number counts per
  repository. `create` prints the qualified id first, and `-o json` carries it
  as `qualifiedId`.
- Anything known only by a uuid gets the full uuid, or the 8-character prefix
  together with what it is and where: "qits-ci run `9677c59a`", not
  `9677c59a`.

An abbreviation that is clear to you is ambiguous to the next reader, who has
no way to tell which repository or project you meant.

## File work, not ideas

For a follow-up, a finding outside your scope or a new direction, file a
ticket or an epic with `qits work create`. Ideas are broad, high-level notes
that only the delivery desk and admins write: an agent is refused every idea
write, and linking work to an idea (`inspiredBy`) too. Read them freely with
`qits ideas list` and `qits ideas details`, and to have one filed or linked,
ask the desk with an `@desk` comment on your work item.

## Commit subjects name the work

Every commit subject names the ticket, epic or task it belongs to, by
qualified id: `term(<project>-<n>): message`, for example
`feat(qits-1337): refuse malformed commit subjects`. The term is free (feat,
fix, docs, chore...), and a commit for several items lists them
comma-separated: `fix(qits-1, qits-2): ...`. The id is the one the dispatch
prompt names, and the one `qits work` shows.

qits-githost refuses, on every repository, any new commit whose first line
fits none of these variants:

- SUBJECT `feat(qits-1337): ...`, the one your own work takes.
- BUMP `bump(<group>): <n> dependencies`, written by qits-maintenance.
- RELEASE `release(<version>): ...`, written by the release.
- PLATFORM `chore(platform): ...`, the platform's own housekeeping.
- MERGE: any merge commit, whatever its message; the commits it brings in
  are checked.

A push into a repository with no refs yet is adopting history and is not
checked. There is no opt-in file, no exemption and no break-glass: fix a
refused commit with `git commit --amend` or `git rebase -i` and push again.
On a workspace branch, where the daemon pushes, its push was refused, so
`origin/<branch>` never moved and the refused commit was never accepted:
amending it is fine, as long as you rewrite nothing at or before
`origin/<branch>`, and the daemon pushes the fixed commit.
`GET /projects/api/repositories/{id}/commit-subjects` reports, per variant,
how a repository's recent commits classify.

## A release request per repository, and it is the only way to ship

Nothing reaches the running platform because you pushed it. For each repository
you changed, ask for its branch to be released:
`qits release-request create --project <project> --repository <repository>
--branch <your branch>`. What it carries comes from the work item your branch
names, not a stated summary; an older CLI that still asks for `--summary` takes
any text and ignores it.
`qits release-request list` shows what is open for a repository, and
`qits release-request join --request <id> --branch <your branch>` adds your
branch to a request that is already open. If a request is open, join it — do not
wait for it to finish and do not open a second one beside it. The wrapper's
`WORKSPACE.md` carries the same API as a plain HTTP call, with the curl body, if
you ever need it without the CLI.

A request's state, verbatim from `qits release-request --help`: PENDING (waiting
for its builds), READY, RELEASED (the tag is cut, waiting on its remaining
gates), FINALIZED (the tag is merged into main, done), REJECTED (a gating build
was red), FAILED (the release itself failed), CONFLICTED (the branches do not
merge), WITHDRAWN, and OBSOLETE (a later request for the repository superseded
this one before it finished).

A REJECTED or CONFLICTED request comes back by itself when one of its source
branches gets a new push. Fix the branch and push; do not open a second request.
When a build was red through the platform's fault rather than the code's — a
flaked container, a registry that was down — retry that run with
`qits ci retry <run id>`, and find the runs with
`qits ci runs --release-request <id>`. A red automation — a dependency
bump, golden recordings — is not a run to retry: re-run it with
`qits release-request regenerate --kind <kind>`. `withdraw` is only for
a request that must not ship, because the change is wrong or nobody wants
it any more: WITHDRAWN is final.

When one source alone holds a shared request back (it conflicts, its check is
red, or it is not ready), move it out to the request queued after it, so the
others release:
`qits release-request move --project <project> --repository <repository>
--request <id> --branch <branch> --reason "<why>"`. The request refolds
without it, and the branch releases from the next request once this one has
ended; you are told `fyi: your <branch> moved from <request> to <request>`.
Never force-push a branch to take it out of a request, and do not hold the
other sources while you fix it. If your own branch blocks a shared request,
move it yourself; another agent's branch is that agent's to move, or the
delivery desk's.

## Waiting for your branch or a run: declare it and end your turn

A release takes minutes to hours. Do not poll for it, in a loop or by hand, and
do not sit idle at the prompt: an agent that ends its turn with nothing declared
reads as blocked on a person. Declare what you wait on and end your turn:

    qits wait branch <your branch> --repository <repository> --until live   # this repository's release is live
    qits wait branch <your branch> --until live                             # live in every repository it is in
    qits wait ci-run <run id>
    qits wait work <work id> --status VERIFIED --timeout 2h

The command returns at once. While the wait is open, your work item reads
"waiting on" its label, not blocked. When the request, run or item reaches what
you named, or the timeout passes, the platform gives you a new turn that says
which. Then carry on: a REJECTED request means fix and push, then wait again.
`qits wait list` shows your open waits and `qits wait cancel <id>` ends one.

A change that reaches a repository only through a machine bump (an adoption, a
pin, a golden master) has no branch of yours there, and a branch wait on the
bump's `maintenance/` branch never fires: the delivery ledger follows only a
request's named branches, so the platform refuses it. Wait on the requests
instead, by the bump branch when you know it, or by the repository when you do
not, since the bump may land in a later request under a new name:

    qits wait --event ReleaseRequestStateChanged --when 'branches[]=<bump branch> state=FINALIZED' --when 'branches[]=<bump branch> state=REJECTED'
    qits wait --event ReleaseRequestStateChanged --when 'repoName=<repository> branches[]^=maintenance/ state=FINALIZED' --when 'repoName=<repository> branches[]^=maintenance/ state=REJECTED'

When it fires, check that your change is in the request that finished; if not,
wait again.

## Ask the delivery desk

To ask the project's delivery desk for something (an approval, an action your credential
cannot do, a decision), write a comment on the work item that starts with `@desk` and says
exactly what you need. An `@desk` comment prompts the desk through its triggers (qits-1660);
the Desk page lists it, with a link to the comment. Do not block yourself on "a person" for
what the desk can do, and do not wait for its reply on some generic event.

After asking, wait for the answer with `qits wait`: on the comment thread, or on the outcome
itself, the request's or the item's state. Prefer final states (FINALIZED, REJECTED, FAILED,
VERIFIED). Wait on your branch, never on a release request id or a fold's sha: the request
that carries your branch changes when it refolds, queues behind a frozen request, is handed
on at a release or is superseded, and your branch does not. A branch wait also returns early
when your branch fails its build, conflicts or is withdrawn. You need no wait to hear of a
failed build or a move: the platform tells you `fyi: your <branch> failed its build in
<request>` and `fyi: your <branch> moved from <request> to <request>`.

## Open them early; do not batch

Open each repository's release request as soon as that repository's part is
ready. The platform is resource-restricted, and a request you hold back so it
can go out together with others lengthens every cycle behind it — yours and
everybody else's. Ship the piece that is done.

## The gate

A release request folds `main` with its source branches and builds that fold.
The repository's `.config/qits/release.yml` returns the verdict, and a green
verdict is the whole quality gate: every step of that pipeline gates and no step
may opt out (the wrapper's `README.md`, "Branching model"). There is nothing else
to satisfy and nothing to bypass.

That gate runs the whole suite, so do not run it locally first. Before you push,
run only the tests you know your change affects — the new ones and the existing
classes covering the code you touched — on a best-effort basis, and leave the rest
to the gate. A full local run duplicates work the release request is about to do,
on a platform where that capacity is shared.

For a deployable service the primary gate is a successful deployment. Such a
repository is FINALIZED into `main` only once the deployer reports that version
live; a repository that declares no `.config/qits/deployments.yml` — a library,
an SPA, a docs repo, the wrapper — is finalized at the release itself, because
nothing will ever deploy it. So `main` moves last, and merged is not released: a
branch that merged proves nothing until its version is live.

## Libraries pull their consumers along

When a library releases, you do not go around updating the things that depend on
it. qits-maintenance notices the new version, commits the bump onto a
`maintenance/*` branch in each consumer, and that branch goes through a release
request like anything else. Forcing this by hand is for work that genuinely
cannot wait. Never move a pin or a submodule gitlink yourself — the bump owns
it, and a hand-written pin is overwritten by the next one.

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

## Verify each deliverable on the running platform

For every deliverable, check it on the live platform, as far as is sensibly
doable without causing data loss or disturbing somebody else's work. Call the
endpoint, look at the page, read the event, query the logs. A passing test suite
is not the claim being made: the claim is that the behaviour is there in the
environment, and only the environment can answer it.

## Transition when the phase is done

When a phase is finished, transition the ticket or epic with the transition
tool. A transition normally hands you the next phase's instruction in the same
session, so it is not bookkeeping you do afterwards — it is how you are given
your next task. Transition when you are done, and read what comes back.

A phase that does not finish has two other words, and neither of them is a
status you fake. If the phase cannot go on — waiting on somebody, on a
decision, or on an API that is shut to you — **block it** with `work_block`,
for a ticket or an epic alike, and say what is in the way: the
reason is required, it lands on the thread, and while the flag is set nothing
dispatches an agent onto that phase again. It is temporary and scoped to the
phase it blocks, so the next transition clears it. Moving a status back corrects
a claim that turned out wrong; it is never how a phase reports that it failed.
A verification that finds a defect it can fix is not stuck either: fix it on
the same branch, release it and verify again, with the item left at
VERIFYING. Block only for what you cannot resolve yourself — a decision only
a person can make, an API your credential cannot use, or someone else's
unreleased work. If the work is not stuck but has been decided against,
**drop the ticket**: `DROPPED` is reachable from
every status that is not already closed, and it is what stops abandoned work
from sitting at `REFINED` looking like work that is ready to be picked up. A
dropped ticket reopens to `REPORTED`, because changing your mind about
abandoned work means asking again what it is for.

## The workspace is resolved last

Only once every component you touched has been released, and the ticket or epic
has been transitioned to VERIFIED, do you trigger the release or integration of
the workspace. There is no `qits workspace` verb, and for the workspace branch
the mechanism is the wrapper repository's own release request: a release deletes
its source branches, and a workspace branch that is gone is a workspace that is
resolved. That is the signal the work is closed.

This is emphatically **not** the end of the implement phase. A ticket's implement
instruction forbids integrating the workspace, because the verification that
follows runs in this same workspace and needs it alive. For an epic, "integrate
the workspace" means at the end of the whole epic, not at the end of a task
inside it. When in doubt, leave the workspace standing: somebody can always
resolve it later, and nobody can bring it back.