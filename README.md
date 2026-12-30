# qits-projects-goservice

qits-projects, rewritten in Go (epic qits-3369): the Java service's (`qits-projects-service`) API
without release requests and repositories. Release requests move to qits-release (epic qits-3367),
repositories to the githost (epic qits-3368); this service will call them over their APIs.

**Every route of the Java service that stays in qits-projects is served (qits-3390 to qits-3396).**
The service starts, migrates its databases and checks every caller's roles as the Java service does.
The routes answer as Java did; this service's golden masters, which started as the Java
recordings, check it (see "Contracts").

It serves `projects-go.qits.<domain>` while the Java service keeps `projects.qits.<domain>`
(qits-3397 moves the name at the cutover).

## Routes

Every route of the Java service that stays in qits-projects, under the same path. `internal/api`
holds the roles of each, those of its Java controller's `@RolesAllowed`; the routes themselves come
from `docs/openapi.yml`, see "The generated API".

| Routes | Count | Feature |
|---|---|---|
| `/projects/api/projects…` (without repositories), project events, `/guide` | 9 | qits-3390, served |
| `/work…`, `/projects/{project}/work…` | 24 | qits-3391, served |
| `/ideas…`, `/pitches…`, `/work/{qualifiedId}/dossier…`, `…/dossier-assets…` | 22 | qits-3392, served |
| refinement rooms, designs, prompt drafts and attachments, room events | 23 | qits-3393, served |
| `/agent-surfaces`, `/agent-mcp-catalog`, `/agent-capabilities`, `/agent-configuration` | 13 | qits-3394, served |
| front desk, desk triggers, named agents, `/pins` | 8 | qits-3395, served |
| the desk's new conversation (no Java route) | 4 | qits-5513, qits-5859, served |
| agent waiting | 1 | qits-3396, served |
| the image store (no Java route) | 4 | qits-5210, served |
| `GET /projects/q/health/ready`, `…/live`, `…/started`, `GET /projects/q/openapi` | | |

A route checks the caller first: no or an invalid bearer is 401, a token without one of the route's
roles 403, and the idp out of reach 503. Then the route answers.

## The generated API (qits-4859)

`openapigen` makes `internal/apigen`, the types and the routes, from `docs/openapi.yml`. Run it after a
change there and commit what it writes: `go run qits.wohlben.eu/qits-integrations-golib/openapigen generate`.
The release's gate runs its `check`. A status, a field or an enum value the document lacks does not
compile. A refusal (`app.HTTPError`) of a status the operation does not name there is a 500, so a new one
goes into the document first. The routes that are no operation stand in `openapigen.yaml`. A body the
document marks `x-qits-raw` is checked by its operation, in the operation's own words.

## Repositories

Two routes also create or remove repositories: `createProject` and `deleteProject`. They
stay here; the githost will do the repository part.

One route is registered loosely: `GET /work/{qualifiedId}/dossier-assets/{assetId}/content`
overlaps `GET /work/archetypes/{archetype}/schemas/{door}`. JAX-RS lets the literal segment win; Go's
ServeMux refuses the pair. So the first is registered with parameters for its later segments and
checks them itself (`Route.Loose`).

That route is a figure's address in a dossier page, on `QITS_PROJECTS_PUBLIC_URL` and with the epic's
qualified id: `https://projects.qits.<domain>/projects/api/work/qits-100/dossier-assets/<assetId>/content`
(qits-5256), so an agent fetches the figure with its bearer and nothing but the page. The line to paste
escapes its label as the image store's does. Pages stored before hold `/epics/<epicId>/dossier-assets/<assetId>/content`,
which no route serves; they are not rewritten, and a page references its figures in both forms, with
or without a host. `work dossier assets` lists the served address of each.

A pitch's agent is a named agent of the project, or the platform's UI builder: `app.Deps.NamedAgents` (the desk's resolver)
names the agent a token subject belongs to, from what qits-workspaces said of its agents.

The repository writes are a third seam, `app.Deps.Repositories`: `internal/repostub` answers the
wrapper row as created, without creating it, and deletes nothing. Each call logs a warning. The
githost has no write API for them yet (epic qits-3368); the cutover must connect them.

## Refinement rooms

`internal/refinement` (Java's `refinementhost` and the refinement controllers). A room belongs to
one REPORTED epic or ticket, holds its designs, prompt draft and images, and is a session beside the
platform's one front desk, whichever project its item is of (qits-5404). Java's limits stay, but for whom the
first one counts: 4 rooms wanted at once, of all projects together, since they share one workspace (409
`REFINEMENT_SESSIONS_FULL`), 4 hours of idle before a room is no longer wanted (one hour once its item is ready for dev), a design of at most
4 194 304 bytes, an image or a draft of at most 2 097 152. An image must be PNG or JPEG by its
bytes.

- **A room is a session of the desk** (`app.Deps.Desk`): each open, demand, stop and discard
  tells qits-workspaces which sessions are wanted, and what it says of the room's own
  session is the room's `runtimeStatus` and `runtimeError`. A room that was stated as running but is not in
  the answer was not taken: it is `FAILED` and says so, and the keeper states it again. `ensure-container` still answers a
  fresh `technicalProcessId` that is stored nowhere. Java keeps a settled process under it in
  memory, readable only through `GET /technical-processes/{id}/events`, and that API moves to the
  githost (epic qits-3368). No consumer reads it: the qits CLI's `work refinement open` prints the
  id, the landing app reads only qits-workspaces' processes. Storing it here would have no reader
  (qits-3455 leaves it; the cutover decides who answers that path).
- **The rooms of all projects** (qits-5418): `GET /projects/api/refinements`, narrowed by `?project=`, is
  `qits projects refinements`. It shows a caller the rooms that the lists of the single projects show it,
  so a credential bound to one item gets that item's room only. Its reads are four, however many rooms there are.
- **The agent goes an hour after its item is ready for dev** (qits-5413). The desk's keeper keeps in
  `refinement.ready_since` when it first saw the item at READY_FOR_DEV or later, and clears it when the item
  is before that again. An hour later the room's agent is removed at qits-workspaces, once it neither works
  nor has a message it has not heard, and was not used for 10 minutes, and the room no longer counts towards the 4; while the agents cannot
  be read, none is removed. The room stays, and opening it starts an agent with the earlier conversation,
  which goes an hour after its last use. `config.Desk.RoomWanted` is the rule whether a room wants its agent.
- **A room's token is minted by qits-workspaces**, as every agent's. The sweep, at start and every
  hour, discards rooms whose item is gone, DONE or DROPPED. A project that is deleted takes its rooms with it.
- **The work APIs discard rooms through `app.Deps.Refinements`**: every move to DONE or
  DROPPED (by status, batch transition, PUT or the platform itself) and the delete. Until then its designs,
  images and draft stay, for who verifies the item; Java ends a room at IMPLEMENTED.
- **An epic's dossier inlines figures** from its room through `app.Deps.Figures`.
- **The live stream** (`GET /projects/api/live`, qits-5603, `internal/livestream`) is what an open page
  follows, over the package `live` of qits-integrations-golib: `?refinement=<item>` tells what changes in
  one room (each open and discard, and each debounced hint of session, chat, draft, images and designs) and
  which of the project's other rooms open, go or change their session, `?agent=<name>` one named agent's state, first as it is now. It asks what `getRefinement` and
  `listAgents` ask of the caller. It keeps nothing, and tells only the pages of its own process.

The tables (`V0008__refinement.sql`) keep Java's ids, columns and timestamps, but for the token
columns, which `V0023__drop_the_desk_token_columns.sql` dropped, and `ready_since` (`V0025`). The import copies the rows as they
are, then moves the identity sequence of `refinement.id` past the highest id.

## The image store (qits-5210)

`internal/images`: images an agent, a desk or a person uploads to a project, to link from a comment,
a dossier page or a prompt. No Java controller has it; the roles are in `internal/api`
(`ImageController`).

| Route | Roles | CLI |
|---|---|---|
| `POST /projects/api/projects/{projectId}/images` | admin, admin-agent, desk-admin, desk, agent | `qits images add --project` |
| `GET /projects/api/images/{id}` | admin, admin-agent, desk-admin, desk, agent, system | `qits images show --id` |
| `GET /projects/api/images/{id}/content` | admin, admin-agent, desk-admin, desk, agent, system | (the bytes) |
| `DELETE /projects/api/images/{id}` | admin, admin-agent, desk-admin, desk, agent | `qits images delete --id` |

- **Upload**: `{"dataBase64": "...", "label": "..."}`, base64 decoded as a prompt image's is
  (standard alphabet, padding optional, no line breaks). The type is read from the bytes alone
  (`internal/imagetype`, which the prompt images share): PNG, JPEG, GIF and WebP; anything else, SVG
  and text included, is a 400 naming them. Over 5 MiB decoded (5 242 880 bytes) is a 413. A blank
  label is none; a label is one line. A caller whose token names a project (an agent's or a desk's)
  uploads to that project only (403), an agent whose token names none, and the platform's UI builder, to every one: an image is a
  project's, no item's; an unknown project is a 404.
- **The answer** (201, and the same shape from `GET /images/{id}`): `id`, `projectId`, `projectSlug`, `label`,
  `mimeType`, `size`, `createdAt`, `path` (`/projects/api/images/{id}/content`), `url` (`path` on
  `QITS_PROJECTS_PUBLIC_URL`) and `markdown`, `![<label or "image">](<url>)` with `\`, `[` and `]`
  of the label escaped.
- **Who reads**: every role above with a bearer; no anonymous and no cookie access. A caller whose
  token names a project, but for the platform's UI builder, reads only its project's images: another project's is the 404 of an unknown id. The
  bytes are served under their stored type with `X-Content-Type-Options: nosniff`, the dossier
  figures' sandbox `Content-Security-Policy`, `Content-Disposition: inline` and `Cache-Control:
  private, max-age=300`, never compressed.
- **Delete**: the uploader (the name a comment's author is: the agent id, else the principal) and
  qits:admin and qits:admin-agent (qits-5558); anyone else is a 403. The row and its bytes go; a link to it shows as missing, and a
  browser may keep a copy for the five minutes of its cache.
- **Retention**: an image is kept until it is deleted or its project is (`on delete cascade`). The
  table is `V0022__images.sql`, the bytes in Postgres beside their sha256.

## Agent configuration

The surfaces, the MCP catalog, its credentials and the harness capabilities live in
`internal/agentconfig`; the shipped surface and guide texts in `internal/agentdefaults/texts`,
extracted from the Java classes `AgentSurfaceDefaults` and `DevelopmentGuideDefaults` (a test pins
each text's checksum and their count). At every start the service writes each shipped surface and
guide part it lacks and rolls an unedited shipped prompt forward to the current text, as Java does.
The guide reads its parts and each holder's brief from these surfaces.
A worker reads the variant `project-agent`; its token does not tell it from the agent of one item, so
`internal/guide` asks qits-workspaces. When that does not answer, it is a 503 with the queue on, else the
variant `agent`. The desk's guide leaves out the sections of the flow about writing code (`notForTheDesk`).
The ad-hoc guide has one more part, fixed in the code, for a caller with `qits:admin-agent` (qits-5065);
the hash is that of the text the caller gets.

A credential's value is read in one place: the agent configuration document that qits-workspaces
fetches for its agents (`DocumentForSpec`). `GET /agent-configuration` answers a readout of
it instead, each external server with `credentialSet` and no `headerValue`, to every role Java admits
there (qits-3435: it used to carry the value, `qits:agent` included). No answer, log line, revision
snapshot, event or error carries it.

An external server whose credential is not set is left out of the document, with one WARN naming the
server, the surface and the credential key; the readout says `credentialSet: false` (qits-5154).

## The front desk

`internal/desk`. There is one desk and one UI builder for all projects (qits-5404). They and one session for
each refinement room in use, of any project, run in the one workspace of the platform's own project, the
one with the slug `qits`: the home. No other project has any of its own. The agents run in qits-workspaces
(qits-4851). This service says which of them are wanted and answers the front desk's and the agents' APIs
from what qits-workspaces tells of them. It starts no container, takes no lease and mints no token for them
(qits-4856).

1. Something wants the desk (`FrontDeskDemand`): the home's lifecycle `ALWAYS_ON`, its delivery on, a
   use within the idle window (4 hours), a refinement room in use, or a named agent in use. Then its
   row is `desired RUNNING`.
2. `desk.Runner` (`internal/workspaces`) is told all agents in one statement for the home, each with its
   surface, its role and the session it resumes. A room's agent is `refinement-<qualified id of its item>`.
   A desk nobody wants is told as none. An agent that a statement leaves out is removed, so nothing is
   stated while anything it needs cannot be read; a room without its item, or whose project has no slug, is
   left out alone. Without a project `qits` nothing is stated.
3. What it answers is kept: who runs each session (`runner_agent`), and each session's id and state on
   the desk, the named agent and the room.
4. The prompt and last-answer APIs ask the agent there. A prompt is queued until the agent's session
   takes it; an agent that qits-workspaces has not started yet is a 503.

The doors `/projects/{projectId}/agents…` and `/projects/{projectId}/front-desk/…` answer for the one desk and
the one UI builder whichever project they name. It must exist (404), and the caller must be one that may act
in it (403).

**The keeper.** Runs at start and every `QITS_PROJECTS_DESK_SWEEP_INTERVAL`: it tells qits-workspaces the
agents again and reads their state. Hourly, and five minutes after a
read that gave none, it reads the harness report of the workspace they run in
(`GET /workspaces/container/{id}/agents/available`) into the harness catalogue (`internal/desk/catalogue.go`). The desk has no timer of its own (owner ruling):
nothing prompts it on a schedule. That its conversation is replaced at rest once it is old (below) is no
notification, and so no exception to that.

**What other projects have left.** Until qits-5404 each project could have a desk, a UI builder and rooms in a
workspace of its own. The keeper lets go of them: it tells qits-workspaces an empty statement for such a project
if its desk's row says `on_workspaces`, and once that is taken, else at the next pass, it deletes the project's rows of
`front_desk`, `named_agent` and `runner_agent`. The session ids it deletes are in the log. The desk's trigger windows stay.
`front_desk.lifecycle` in another project's project.yml is ignored, as its `front_desk.delivery` is: the reconcile logs a
warning and stores `ON_DEMAND`.

**Named agents**: `desk` (surface `project.work`, the desk's own session) and `ui-builder` (surface
`project.ui-builder`). The desk is kept running. The UI builder is stopped after an hour without use
(`QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT`, qits-5412): nobody asked for it, it has no message it has not
heard, and it neither works nor ended a turn within that time. An agent whose container was replaced says
idle, but not since when, until its next turn: then the last activity a pass saw counts
(`runner_agent.last_active_at`, qits-5413), for the rooms too. Its session id stays, so opening or
prompting it goes on with its conversation. While the agents cannot be read, a pass that would have to
know changes nothing. The open pages are told the agents' states on the live stream; no event says
them (qits-5603).

**Leased desks** (qits-4856). An installation whose desks are still leased at qits-system must first
run 2026.1224.125107, which moves them to qits-workspaces: no code here ends a lease.

**One delivery desk** (qits-5058). The delivery desk of the project `qits` serves every project;
there is no second one. `caller.IsPlatformDesk` is the rule: a token with `qits:desk` and no wider
role, whose `project` claim is the id of the project with the slug `qits`, covers every project.
So does such a token with no `project` claim (absent, null or blank) whose `context_kind` is
`desk-delivery` (qits-5426); it acts from the project `qits`. `internal/server` reads the id of
`qits` for a desk's request. When it cannot be read, a desk with the claim covers its own project
only; the desk without it still covers every project, but `start_refined` does not hold. `front_desk.delivery` in another project's project.yml is ignored: the reconcile logs a
warning and stores it as off, so it starts no desk, mints no desk token and gives nobody a right. No
other desk, and no agent whose token names a project, covers more than its own project; for the UI builder and
an agent whose token names none see "Who may do what". `start_refined` of
`qits` holds for the items of every project (qits-5340): while it is on, the desk moves a REFINED item
to READY_FOR_DEV. While it is off, a REFINED item of any project waits for a person.

**Desk triggers** (`internal/desktriggers`, Java `desktriggers`, qits-3455). The listener
`projects-goservice-desk-triggers` reads the platform's events from the head of the log; each
source finds triggers in them, and the triggers of every project go into the open window of the
platform's delivery desk. `desk_trigger_event.project_id` says which project a line is
about; the message puts `[project <slug>]` after its item unless that is `qits`. A closed wait goes to the
project that declared it. What `/desk` shows of such a line (`shown_ref`, `shown_project_id`,
`shown_label`, qits-5450) is the wait's label and its subject, found by `subjectKind`, `subjectRef` and
`subjectQualifiedId` of the event within 3 s: a work item in the own database, a release request at
qits-release. One that is not known or cannot be read is shown without a link, and the desk gets its
turn all the same. `item_ref`, `label` and `cause` keep the wait's id, the turn and the matched event.
A message (qits-5559) starts with `Desk trigger <window id> · guide <guide hash>`; then each thing that
happened is one line that says by itself what it is. What the hash is for stands in the
desk's brief. A title is cut at 80 characters, and text from elsewhere cannot start a line: the further
lines of a wait's turn that has many are set in. Titles and reasons from outside stand in quotes, as a JSON string
that is cleaned and cut before it is quoted, and so does a name that is not one plain word (`outside.go`,
qits-5625). The new comments on one item are one line with their number and authors.
No time is set for collecting (qits-5067, owner ruling): an idle desk is sent the open window at once,
and a desk that works collects until its turn ends. The end of a turn is the signal by which the agents
get their notices: qits-workspaces' `AgentActivityChanged` with `waitingSince`. It, and every admitted
event, wakes the sweep; `_SWEEP_INTERVAL` is only the floor under a lost signal.
A window closes only while no other one of the project is OWED, SENT or
QUEUED and a turn ended after the last message was taken, so that a burst starts one turn, though the
desk still reads idle just after a message; a desk that shows no turn holds the next one up for
`_CONFIRM_WITHIN`. A desk that is stopped or being made again is not idle: its window stays open.
An event that a wait of the desk matches comes in one message with that wait (qits-5096): a
`work-verified`, `issue-answered` (not a comment), `request-failed` or `target-connectivity` line stays
back until the `DeskWaitClosed` whose `matchedEventId` is its event is there, or until 19 s after the
event; the other lines of its window go at once. A line that comes after such a wait was told is kept in
the wait's window, dropped with the reason `wait`.
The sweep closes the window into one message (OWED), drops the lines that no longer hold (REDUNDANT
when none is left) and hands it to the desk at qits-workspaces while it holds the window's lock, so that
two replicas tell it once (QUEUED). qits-workspaces keeps it until the desk's session took it: the window
is DELIVERED once the desk has nothing unheard. It never goes by the text, so a message in an older wording
is confirmed too. One that a desk idle for `_IDLE_WITHIN` does not take is
UNDELIVERED, with an issue filed as `qits-projects` (qits:system) that the turn taking it resolves; while
the desk works it waits. A message whose handing over broke off stays OWED and is told again: a doubled
one costs a turn, a lost one is worse (qits-4770).

**The opening message** (`opening.go`, qits-5515). A desk whose conversation is new is told once what
is open for it: the held deployments and release requests, the requests that need its approval, failed or
stopped moving, the comments to @desk without an answer (of the last 24 hours; older ones are counted), its
open waits, the blocked items, the issues it filed, and counts of quiet agents, items without a holder (those
that others work on, on an `external/` branch, apart) and nodes in maintenance (`GET /nodes/api/nodes` of the nodes control service). All of it is read
from the platform when it is sent, at most 30 s long; nothing is handed over between conversations (owner
ruling). A section has at most 20 lines, and one that could not be read says so. The pass that records the
desk's new session at qits-workspaces owes the message in the same transaction, while delivery is on
(`OweOpening`). It is a window of its own with one line of the source `desk-opening`, so it is handed
over, confirmed and given up on like every other one, but goes before them. One that is still OWED when
the conversation changes again serves the new one. No other window goes out to a conversation that no pass
recorded yet. `GET .../desk-opening` (`qits projects desk opening`) answers the text and sends and writes
nothing.

**A new conversation** (`internal/desk/conversation.go`, qits-5513). The desk's conversation is replaced by
an empty one when it is old, or when a person asks. This service keeps that it is wanted;
qits-workspaces decides when it is safe and does it: no turn, background work, dialog, half-typed prompt or
unheard message, and some quiet minutes.

- **The setting** is `front_desk.new_conversation_every` in the project.yml of the project `qits`, a duration
  such as `24h`, at least `1h`. Absent or `0` is off, the default. It holds from the keeper's next pass on. In
  another project's file it is ignored with a warning.
- **The request** stands on the desk's row (`end_session_id`, `_asked_at`, `_asked_by`; no name is the
  schedule). The keeper makes it once the conversation is older than the setting, counted from when its session was
  first recorded (`session_since`) or from the last cancel; one of an unknown age is due at once. It is one
  statement in the database, so of two replicas one asks. A request for another session than the present one
  counts for nothing.
- **It is stated** as `endSession {sessionId, askedAt}` of the desk's entry each time the agents are told.
  `endSessionWaitsFor` of the answer says why it goes on still; a qits-workspaces without the field says nothing.
- **It ends** in the transaction that records another session, which also owes the opening message. A restart
  that goes on with the same session ends and owes nothing.
- **No trigger is lost.** The lines of the open window are not merged into the opening message: they follow it as
  a message of their own. While the desk that had a session reports none, it is not idle, so nothing is typed before
  the opening is owed. That holds for ten minutes at most after its harness is up: one that never reports a session gets
  its triggers then, without an opening message.
- **By hand:** `qits projects desk conversation new`, `show` and `cancel`. `new` with an open request changes
  nothing, and is a 409 while the desk has no session. `cancel` restarts the count, but only when there was a
  request. Whichever project they name, it is the one desk's conversation.

**The harness of the next conversation, and a new one at once** (qits-5859). Every change begins an empty
conversation, whichever harness runs before and after.

- **The choice** (`harness.go`, `front_desk.next_harness`; `qits projects desk harness [CLAUDE|AGY]`) ends nothing. It
  is stated as `harness` of the desk's entry and holds from the next new conversation on, the daily one included. While
  nobody has chosen, none is stated, and the desk keeps the one it runs. The harness of the surface `project.work` on the page Agent
  configuration is another setting: it says whose model and effort that page holds.
- **Not signed in** is a 409 `NO_HARNESS_USABLE`, for the choice and for a request by hand, after the desk's
  workspace was asked once more. A request that is open then, the daily one too, is not stated: it waits with
  `HARNESS_NOT_USABLE` until somebody signs in or chooses the other harness.
- **At once** (`new --force`): `end_session_forced_at` equals `end_session_asked_at`, and the request names no session, so it
  is about whichever the desk has, or its start that has none. It replaces a request that waits. qits-workspaces does
  each `askedAt` once, so a later one always gets a later time. It is done when the answer to its statement has no
  `endSessionWaitsFor` (`settleForced`); then it names the session that ended until the new one is recorded, or is over when there was none.
- **A qits-workspaces from before qits-5859** says no `harness` of its agents. It ignores the choice and refuses a
  request without a session, so Antigravity and `--force` are a 409 there, and an open forced request is not stated.
- `GET .../front-desk/conversation` has all that the page `/desk` shows: `harness`, `state`, `startRefusal`,
  `nextHarness` with `nextHarnessChosen` and `nextHarnessRefusal`, `harnesses`, and in `request` also `forced` and `ended`.

**Two services tell of the machines** (nodes-144): qits-system by its targets, the nodes control service by its
nodes, until qits-system is gone. A target and a node are the same machine when they have the same id or the same name. Either
service may be there alone, and the desk hears each thing once:

- A machine is offline while either says so; only a change of that is a line. The nodes control service says it
  after some minutes without contact, and its line gives the time of the last contact.
- A word of qits-system about a machine stands against a newer one of the nodes control service for 10 minutes. After that the newer
  one holds, as qits-system or its runner may be gone. A node that called again after the desk was told that it is offline, and is lost once more, is always news.
- Two nodes, or two targets, are never the same machine, also when one takes over the name of the other.
- **A machine that comes and goes**, as a laptop that wakes and sleeps: it is told at once that it went and that it is
  back. From the third change within 30 minutes on, the newest one waits until 30 minutes after the last message about the machine, and says
  how often it changed within an hour. A wait of the desk that matches the event is told at once.
- A maintenance that starts while the other service has one is a line only when it ends more than 2 minutes later. The
  end is a line when neither has one any more.
- A kill for memory that both tell of within 3 minutes is one line. The one of the nodes control service names the
  container or service; it is about the platform's own project, because that service knows no projects. When
  qits-system counted more kills than the lines have, its line comes too. So a second kill on the same machine within those minutes
  can stay untold when qits-system told first.

The sources ported are the event-driven ones: `wait` (DeskWaitClosed), `work-verified`,
`issue-answered`, `desk-mentioned` (this service's own EntityTransitioned and EntityCommented), `target-oom-killed` (qits-system's TargetOomKilled and the nodes control service's NodeContainerOomKilled, see below), `wait-broken` (AgentWaitClosed), `dialog-open` (AgentAttentionChanged with the code DIALOG_OPEN, one line for each dialog: an agent has stood at a dialog that only a person can answer for 5 minutes, qits-5596), `target-connectivity`
(qits-system's TargetConnectionChanged, TargetMaintenanceStarted and TargetMaintenanceEnded, and the nodes
control service's NodeLost, NodeBack, NodeMaintenanceStarted and NodeMaintenanceEnded, see below, read
as events rather than Java's scan: a flip of whether a target is reachable, an upgrade counting as
online, and a maintenance start or end, one line each, for the platform's delivery desk; a
disconnect inside a maintenance window says so and that it is not an outage, one after the window
is an outage; what it knows of a target survives a restart in its own lines' causes; only the
newest line about a target holds in a window), `connection-suggested` (the nodes control service's
NodeDirectConnectionSuggested, qits-4986: a node could call another one without a gateway; its line
drops once the suggestion is decided or gone, and stays when that cannot be read within 2 s,
`internal/nodescontrol`),
`approval-needed` (qits-release's ApprovalRequirementChanged: a requirement OPEN that
admits `desk`; its line drops once qits-release's read of the request shows it gone, out of
PENDING and FOLDED, on another fold, or the requirement no longer open), `request-failed`
(qits-release's ReleaseRequestStateChanged into REJECTED, CONFLICTED, SOURCE_MISSING or FAILED, unless an ACTIVE
agent of qits-workspaces is dispatched for, or holds, a work item, of any project, that a `ticket/`,
`epic/` or `external/` branch of the request names, or, said in the line, whether one does could not
be read; its line drops once the request is gone, has left that state or is on another fold) and
`request-stalled` (qits-release's ReleaseRequestStalled, which qits-release publishes once when a
request has sat in PENDING or FOLDED for 2 hours, or in READY or RELEASED for 1 hour; the line names
the state, how long and the detail, and drops once the request is gone, has left that state or is
on another fold). A
request that qits-release cannot read keeps its lines. A line of a source that is gone, such as `capacity-opened`
(qits-5425), is left out with a warning. Not ported:

- The scan sources (`agent-idle`, `ship-missing`), the target listing's
  login on a `target-connectivity` line (the events carry neither), the
  scans of
  `approval-needed` and `request-failed`, and the re-raise of unanswered lines every 2 hours: they
  find triggers because time passed, which is a timer on the desk (owner ruling). Replacing the
  conversation at rest (qits-5513) finds none.
- The parts of `approval-needed` and `request-failed` that read qits-release's tables: the
  request's items' text before an approval line's label, the principal of a decline, and the
  ledger's per-attempt keying of a failed fold.
- A `wait-broken` or `dialog-open` line is not dropped once its agent is gone: qits-workspaces' agent read answers
  no agents when it fails, so a drop would rest on no evidence.
- A prompt that got no answer records only that, never the transport's error text.

Where it is stricter than Java, on purpose:

- A `DeskWaitClosed` is read only under a qits-workspaces
  publisher (`WaitPublishers`): its turn
  goes into the desk's prompt and skips the drops. qits-events takes the publisher as the event
  says it, so this narrows and does not prove. Java reads any publisher. Nothing in this service
  records which waits a desk declared, so a wait id is not checked against one. Like Java
  (`DeskTriggerListener.java:169`), a wait is admitted with delivery off.
- A wait wakes a desk once per project; Java counts every project's lines
  (`WaitClosedSource.java:88`), so one project's wait id suppressed another's.
- What an event says is cleaned before it is stored: the item, the cause and the label on one line
  without control characters, at most 1000 characters; a wait's turn keeps its lines, loses its
  other control characters and is cut at 4000. Java stores them as they came.

**Boot and background parts** (qits-3455):

- **Project config at boot** (Java `ProjectConfigBootPass`): each project's `project.yml` is
  re-asserted and its `ProjectChanged` restated. It runs at every boot, beside serving. A
  `project.yml` that could not be read keeps the stored configuration and is asked for again, after
  10 s and then ever later, up to an hour apart (qits-4626).
- **Idea statuses at boot** (Java `IdeaStatusReconcile`): every idea's status is re-derived; one
  that moved is fixed, named in a warning and announced.
- **SIGHUP** is a log line, not a stop (Java `HangupImmunity`).

Dropped, with the reason:

- `ProjectAnnounceBackfill`: it announces projects created before ProjectCreated existed, once per
  row (`announced_at`). Java has stamped every row it holds, the import copies the stamp, and this
  service stamps at create.
- `StartupSelfSeed`: it registers the `qits` project and its wrapper repository. The import brings
  the project; repositories are the githost's (epic qits-3368).
- The retired-key warnings (`RetiredImageVersionKeys`, `RetiredContainerGitKeys`): they name Java
  settings left in the Java application's environment. This service's settings have their own
  names, read in its own environment, and none is retired.
- `LegacyRunnerClients`, `LegacyRefinementContainers`, `LegacyAgentPlaces`: each cleans up, once per
  boot, what a path retired in 2026 left at qits-idp or on the hosts (runner clients, refinement
  containers, direct agent containers). Java runs them at every boot until the cutover, and nothing
  this service does creates such leftovers.

The tables (`V0009__desk.sql`) keep Java's columns, ids and timestamps, but for those of the desks
this service leased (`V0019`) and of their tokens (`V0023`), and the request for a new
conversation (`V0036`, `V0039`). The import copies the rows
of `front_desk`, `named_agent`, `desk_trigger_window` and `desk_trigger_event` as they are;
`front_desk.project_id` and `named_agent.project_id` must name a project the import brought.

## Name sources

A project's wrapper states where the names under the project's subdomain come from (qits-4993), in
`.config/qits/project.yml`:

    names:
      - application: qits-deployments
        path: /deployments/api/names

- `names` is a list; its order counts, since the first source wins a clash. `application` is the
  name of the application that answers, a DNS label. `path` is the absolute path of its answer,
  without host, query or fragment. Both are required; the same pair twice is refused. Like every
  unknown key of the file, others are ignored.
- Nothing is implied: a missing, null or empty `names` is a project with no source.
- An invalid `names` makes the whole file invalid, like any other bad value in it: a warning,
  "project.yml in the wrapper does not parse", names the key, and the stored configuration stays in
  force, across restarts too (`project.name_sources`).

`ProjectCreated` and `ProjectChanged` carry it as `names`, a list of `{application, path}` in the
same order. `[]` is a project that states no source. The field is left out when nothing is known:
no valid `project.yml` was read yet, or the event is older than the field. A consumer must not read
that as `[]`.

The file is read when a project is created, at every boot, on `projects reconcile`, and when the
wrapper's main branch moves: consumer `projects-goservice-wrapper-config` on the githost's
`SCMPublishCommit`. That one announces only a configuration that moved; the boot and the reconcile
restate it always. So a consumer that starts later finds the current value in the newest of the
project's events, replayed from the log.

An event of another project's repository of the wrapper's name is ignored; one that names no project
makes the service read the project's own file again. The file is asked for by the project's slug and
the wrapper's name (qits-4951). Only the githost's `no-such-path` and `no-such-rev` are a wrapper
without a `project.yml`, and so the defaults. Any other failure, a wrapper it does not find by its
name or an empty list of repositories (its answer to a project it does not know) keeps the stored
configuration, and is asked again at the next pass.

The file a new wrapper starts with is qits-githost's (`internal/wrapper/template/project`).

## How long the events are kept

Each event declares how long qits-events keeps it (qits-5391, `events.Keeps`): `ProjectCreated`,
`ProjectChanged` and `ProjectDeleted` for good, every other event this service publishes 30 days.

## The ids in the events

An event names a thing by its readable id beside its technical one (qits-4970); the payloads and
their fields are the structs of `internal/events`:

| Beside | Field | In |
|---|---|---|
| `projectId` | `slug` | `ProjectCreated`, `ProjectChanged`, `ProjectDeleted` |
| `entityId`, `workId`, `ideaId` | `qualifiedId` | every event about a work item or an idea |
| `rootEntityId` | `rootQualifiedId` | `EntityCreated`, `EntityCommented` |
| `parentId` | `parentQualifiedId` | `EntityTransitioned` |
| `neededEntityId` | `neededQualifiedId` | `WorkNeedMet` |
| `neededBy` | `neededByQualifiedIds`, in the same order | `EntityAssigned`, `EntityBlockChanged`, `EntityCommented`, `EntityTransitioned` |
| `repositoryId` | `repositoryName`, the name at the time | `PitchChanged` |

In every other event `projectId` is itself the slug (the id when the slug cannot be read). A readable
id the service does not know is left out, never sent empty. The fields qits-4970 added are absent in
older events: `qualifiedId` of the idea events, `rootQualifiedId`, `neededByQualifiedIds` and
`repositoryName`. A `PitchChanged` of `VERSION_ADDED` has no `repositoryName`: that write does not read
the repository, and an event never asks the git host.

## Assignees

An epic or a ticket is held by a user or an agent, by id (qits-5034, `internal/assignees` and
`internal/work/assignee.go`): `assigneeType` (`USER`, `AGENT`), `assigneeId` (the subject at qits-idp,
or the agent's id at qits-workspaces) and `assignee`, a copy of the name to show.

- **A write** (create, PATCH, PUT, the transition) states a name, `user:<name>` or `agent:<name>`, or
  `assigneeType` with `assigneeId`; null or blank clears all three. The holder may be an `ACTIVE` agent of
  any project. A name means a user or a live agent of the item's own project; only when it is neither, the
  live agents of all projects. A name that several of them have is a 400 that lists each with its project
  and asks for the id. A name of nobody is a 400 with the names there are, and it is a 503 when the
  service to ask does not answer. The present holder restated is never refused, so an item can be read
  and written back. Its name alone is looked up again in the item's project: it may be a new agent's by
  now. A holder that is still `ACTIVE` keeps the item, also when an agent of the item's project has its
  name.
- **A name alone never means an agent of another project** when nobody wrote it as an assignee now:
  neither for an item from before the ids, nor for the project agent that schedules what it holds.
- **What one holds in every project**: `GET /projects/api/work?assigneeId=`, by the id only. Without
  `limit` it answers every item, also those at an end.
- **Names, not ids** (qits-5035, `internal/assignees/username.go`): an event's `changedByName` and
  `authorName`, and every text a person or an agent reads, name a person by the username. It comes from
  qits-idp's users, kept for five minutes. A write waits at most 300 ms for it; without an answer the
  name is null, never an id. A worker and another agent with a name go by it, also when they have ended.
- **Orphaned work** (qits-5036, `internal/assignees/gone.go`, `internal/work/orphans.go`): an item that is
  assigned, is not VERIFIED, DONE or DROPPED, and whose holder is gone: the user is deleted, the agent is
  not ACTIVE any more, or a name without an id is nobody's. `GET /projects/{project}/work/orphaned` lists
  it at once; when qits-idp, qits-workspaces or qits-release does not answer, it is a 503 and nothing counts
  as orphaned. An item with an open branch `external/<id>` or `external/<id>-…` is held by whoever works
  there, mostly the owner's own session (qits-5515, `internal/work/withoutholder.go`), so it is left out:
  the delivery ledger has a row of the branch that is not LIVE or WITHDRAWN, and it was not given up.
  `Service.WithoutHolder` are the items of all projects whose holder is gone and the started ones that
  nobody holds. An `external/` branch puts them on a list of their own there, also when it is LIVE: others
  work on them.
  A sweep (one replica at a time) keeps since when each holder is gone (`orphaned_work`) and files one
  issue per project (`orphaned_work_issue`) about the items gone for an hour. Comments name the items;
  the description states how many. The service resolves the issue when none is left. When somebody else
  closes it, its items are left alone until their status or their holder changes. The desk hears a
  person's answer, never what the service writes on the issue itself.
- **An agent ended on purpose** (qits-5394, `internal/work/ended.go`): `AgentRemoved` with the reason
  `DISCARDED` unassigns every item the agent holds that is not VERIFIED, DONE or DROPPED. Its status stays,
  and it is not orphaned. After any other reason the lost agent stays the holder.
- **Giving back** (qits-5419, `internal/work/giveback.go`): an agent leaves an open item that it holds to
  nobody only while a need of the item is OPEN; the need may come in the same PATCH. Else it is a 409 that
  says what to do. When a person has to act, the agent files an issue about the item first and then needs
  it at RESOLVED; it may do so for an item it holds, or for a feature or a task of an epic it holds. A
  person, the desk and an ad-hoc agent give back at any time. The service asks qits-workspaces whether the
  agent is an ad-hoc one only when no need is open, and answers 503 when it does not hear. The branch and
  the thread stay as they are.
- **The mark of a returned item** (`entity.returned_at`, `returnedAt` of an item and a list entry): an open
  item whose agent left it, was ended on purpose or was taken off, has it until somebody holds the item
  again. A closed item does not show it (qits-5549). It clears what the item says of its agent's wait, and
  later reports of that wait are ignored. An item that a person held gets none. The queue gives it out before
  all others; no list is sorted by it.
- **Taking over** (qits-5035, qits-5133): a PATCH, a PUT or a transition that gives a held item to
  somebody else, or to nobody, says that it means to, whoever writes, the holder too. The query parameter
  `overwriteAssignee=true` (`qits work update --overwrite-assignee`) says so for whoever holds it. A
  body that states the present holder says so too: `expectedAssigneeId` or, for a holder without an id,
  `expectedAssignee`; null is nobody. A name is compared with the stored one, so a holder that is gone
  can be stated. Else it is a 409 and nothing is written: `"error": "ASSIGNEE_HELD"` when the write says
  nothing, and `ASSIGNEE_CHANGED` when it states another holder, also beside `overwriteAssignee`. The
  message and `holder` say who holds it, and `sendAgainWith` is the parameter that lets the same request
  through. An item nobody holds, and the present holder restated, need nothing. Of two writers that state
  the same holder at the same time one wins: the write locks the item and is judged again when its
  holder changed. No other write touches the assignee.
- **The names** come from qits-idp (`GET /idp/api/user-subjects`) and qits-workspaces (`GET
  /workspaces/api/agents?state=ACTIVE`, with `projectId` for the agents of one project). An answer is
  used for 3 seconds; a name it does not have is asked for again. The agent of one item is called by the item's qualified id.
- **Names from before the ids** get their id once after each start, on every item not DONE or DROPPED,
  with no event and no new `updatedAt`. A name that fits nobody, or a user and an agent, stays as it is.

## The queue (qits-5422)

The platform gives out the work items by itself: it assigns them in batches to its workers, the agents
of qits-workspaces that are bound to no project, and creates and ends workers for that (`internal/work/queue.go`).
**It is set by hand** (qits-5552), with `PATCH /projects/api/work/queue` (`qits work queue set`): the mode, how many items
a worker gets (`perWorker`, 1 to 50, default 10), at how many in work the next worker comes (`newWorkerAt`, lower than that, default 5) and how many workers may share a workspace (`workersPerWorkspace`, 1 to 10, default 1;
sent to qits-workspaces with each creation, qits-5553). `OFF`, the default, makes no pass; `DRY` makes them and only says on `GET /projects/api/work/queue`
(`qits work queue`) and in the log what it would do; `ON` does it. A change counts from the next pass on, and OFF at once. Each one
is a row of `work_queue_setting` with who and when. Off, only who held an item is written (`item_hold`). People with
`qits:admin`, admin agents and the platform's desk change it.

- **In work** are the epics and tickets that a worker holds and that are not VERIFIED, DONE or DROPPED; what
  a standing agent (`developer`) or the agent of one ticket holds counts too. What people, the desk, the
  refinement rooms and the ad-hoc agents hold does not. Features and tasks never count.
- **In batches:** a worker gets its `perWorker` items at once, and whatever the number in work another one for each
  it gave back. Finished ones count for its life, those it gave back not. The next worker is created only when no
  more than `newWorkerAt` items are in work, so with the defaults at most 15 are; until then `note` says how many are.
- **The order**, over all projects: items with the mark of a returned one, then bugs, then priority, then the
  oldest. An item comes when nobody holds it and it is not blocked, reserved, a condition or in unmet need.
  The page names in `heldUp`, with the reason, what the queue leaves alone although it could start:
  - past READY_FOR_DEV an item that no agent held last, by its history: somebody may work on it. The way out is to
    assign it to a worker by hand, as no status leads back. One that an agent held last is in `next`, with a note;
  - a REPORTED item until five minutes after its author last wrote it, or with a refinement room;
  - an item an agent of its own stands on;
  - one that was left to nobody three times within 24 hours, until the third is a day old: @desk hears it once.
    Returns from before a need of the item was met do not count, nor those by a worker that did not run. With
    needs that were met in between, six times are the most;
  - a REFINED item that an agent left, while `start_refined` (below) is off. On, a worker gets it. Any other
    REFINED item waits for whoever schedules it, and is not named.
- **The first status and the prompt** are the `workers` of `.config/qits/project.yml` of the project `qits`, each optional.
  Another project's are ignored with a warning. `open` and `per_worker` there count for nothing.

  ```yaml
  workers:
    start_at: REPORTED   # or READY_FOR_DEV
    prompt: ...          # what a new worker is told
  ```

- **A pass**, every 30 seconds, by one replica at a time: it takes the items of ended workers back, ends
  workers, assigns to the oldest worker with a place (an item goes back to who gave it back only when there is no
  other item and no other worker), and creates a worker when none has one. Every write
  checks that no later pass has begun, and an assignment judges the item again under its lock.
  What cannot be read ends the pass. The request key of a new worker is stored before it is used.
- **A worker ends** when none of its items is open and it has had its `perWorker`, or nothing can start (not within
  ten minutes after it was made, an hour when somebody made it by hand). Always the orderly end; people may force one.
- **A worker that does not work** (`queue_watch.go`) gets nothing more, is named in the page's `note`, and @desk
  hears of it once, on the thread of an item it holds. The queue ends only one that has not run ten minutes after its
  creation: nothing can be lost there. The next one with that harness is then made an hour later, or once another one with it has run; so too
  when the desk ended one that was refused. The desk
  decides about the others: stopped or refused for five minutes, or open items and no sign of life for 30 minutes,
  an hour while its harness reports a turn or background work. Signs are the begin and end of a turn, a push, a
  comment or change by it on its items, a new item, and a rise of the tokens it used, which happens within a turn too.
  That sum is read of qits-workspaces only while the other signs are too old, and is remembered from pass to pass: the first reading counts as a
  sign, and one that fails is no silence. A worker with an open wait of its own is not silent;
  the page shows the wait (`waitsFor`, `waitsSince`). Silent is said once two passes in a row saw it. No worker is created while one is refused or has not run.
- **Work of others:** an item with a branch `external/<id>` or `external/<id>-…`, in whatever status and repository and a
  live branch too, is never given out; `heldUp` names the branch. One that was withdrawn or given up does not count.
  qits-release is asked for each item every ten minutes, and again before it is given out. An item
  without an answer within ten seconds is held up alone; after three of them in a pass nothing more is given out in it, and `note` names the last one and the error.
- **Nothing moves:** when items that can start wait for twelve hours and none was given out or finished meanwhile, `note` says
  so and @desk hears of it once with the reason (the number in work, no room, workers switched off), on the thread of the oldest one that waits; again only after something moved or nothing waited any more.
- **No node has room:** one try, then none until `GET /workspaces/api/capacity` reads differently, at the latest
  after an hour. Meanwhile only the worker created last that takes items and holds at least one gets up to five
  open items, so that the older ones finish what they hold and end (qits-5783).
- **The harness** (qits-5618, `internal/work/queue_harness.go`): `harnesses` of the settings (default `CLAUDE` alone) are those of new workers,
  in the order of their turns. Next is the one after that of the worker created last, ended ones and those made by hand included; when that one is
  not chosen any more, the first. Nothing else is stored. One whose newest report says that it is not signed in is passed over; one that nobody
  reported yet is not. One whose last worker did not run, or does not start, also before its first run, is passed over too, the former for an hour, as is one for which an older
  qits-workspaces made a worker with Claude Code; when all that
  are signed in failed, the queue waits for the first of them; by hand it can be made at once. When none is left no worker is created, and by hand that is a 409 `NO_HARNESS_USABLE`. A creation that is asked again
  with its key keeps its harness, and living workers keep theirs. A worker whose harness is not chosen any more goes on with its items but
  gets none from the queue, only by hand; its free places and its first start keep no other worker back, and it is ended when none of its items is open. `nextWorker` of the page says which is next, after how many items, who was
  passed over, and why one that is due does not come. The model and effort of the surface `project.agent` are for the harness it names:
  another harness runs with its own defaults (qits-workspace-godaemon).
- **The quota** (qits-5720, `internal/work/queue_quota.go`): each pass reads `GET /workspaces/api/quotas`, how much of each usage limit of a
  harness's provider is used. A harness is held back by any limit from 90% on until its reset, and by the 5-hour one from 10% on while the used share is
  not below the elapsed share of its time. It is then passed over with the reason, its workers get no new items from the queue and finish what they have, and
  one of them without an open item ends when the hold lasts more than an hour. Of Antigravity only the group of models counts that its workers use: of the model
  of `project.agent`, else of what they reported. `quotas` of the page shows all, also with the queue off. Without an answer nobody is held back.
  A value without a reset time counts for one window length after its report; from then on `quotas` has that end as its `resetsAt`, so the page and the CLI
  show the limit as not used, as the queue takes it.
- **A worker at a usage limit** (qits-5721; `waitsForQuota` of qits-workspaces, which starts it again after the reset) keeps its items and gets no more. They do not
  count for the next worker, so that another harness goes on. It is called silent an hour after the reset, or twelve after its stop when the reset is not known.
- **By hand** anybody who may assign can give a worker more; they count for when the next worker comes.
- **Workers by hand**, in every mode: `GET` and `POST /projects/api/workers`, `POST /projects/api/workers/{id}/end`. They pass on to
  qits-workspaces, whose refusals and `heldBecause` are handed through, and `worker_by_hand` keeps who did it. The list names
  the open items an end would release.
- **The texts follow the setting** (qits-5423): the desk's brief and guide have parts
  for the queue, `{{if .Queue}}...{{else}}...{{end}}` in `internal/agentdefaults/texts`. `agentconfig.FollowQueue`
  stores the form for `ON`, or the other one for `OFF` and `DRY`, after each change, at each start and before each pass; an edited text stays.
  The other form tells the desk how to give items to workers by hand (qits-5679); the texts of the workers are the same in every mode. What a worker is told at its start is `internal/config/worker_prompt.txt`.
- **Way back:** `OFF`. The workers and their items stay as they are.

A worker schedules a REFINED item it holds while the project `qits` sets `front_desk.delivery.start_refined`.

## After a move

Nothing here starts an agent for one item any more, nor hands one its next phase (qits-5425): the queue or a person
gives the item to a worker, and whoever holds it moves it on. The columns stay, so that an older version can run
again: `entity.dispatch_continues` is written `true` for a new item, as before, and `entity.pre_approved_by` still
schedules an item that carries one, but nothing gives one any more. A stored guide part `guide.agent` stays
in `agent_surface_configuration`, and no version from here on seeds or rewrites it. The surface `ticket.dispatch` still
ships: qits-workspace-godaemon falls back to it, and the pact of qits-workspaces binds the whole list of the surfaces.

`internal/work` (Java `PhaseAdvance`, `AgentWaiting`,
`TicketWrapperDone` and `HeldPreApprovalSweep`).

- **The agent's waits** (`POST …/agent-waiting`, `qits:system`): a wait longer than 60 s reads as a
  block (`AGENT_WAITING`); a named one as `waitingOn`. A sweep every 10 s tells the agent and the
  board of each wait that crossed the 60 s.
- **After every status move** through this service a dropped item's agent is told to
  stop; an item that is refined is scheduled on the pre-approval it carries; one its needs held at
  REFINED is scheduled when they are met (on the needs write, the met need's move, and once at start);
  a VERIFIED item asks for its release, and a VERIFIED ticket with nothing left to release moves to
  DONE (qits-4666). A failure to ask keeps it VERIFIED and is named on its thread once; the
  wrapper-done reconcile (30 seconds after a start, then every 10 minutes) asks again, for an epic only until it was asked for. A
  refusal of qits-release's, a withdrawn request and a branch no agent reported are named once too:
  they wait for a person. A move back to IMPLEMENTED or VERIFYING names the release request still open.
- **The release needs no agent of the item** (qits-5420). A move to VERIFIED, by the status API or a whole
  state, stores `entity.release_due_at` in its transaction, so a restart before the asking loses nothing:
  the reconcile takes the item up. It asks for the branch with exactly the item's name (`ticket/<id>`,
  `epic/<id>`), in every repository of every project where the delivery ledger or the git host has it, and
  for the branches that an agent of the item reported. Any other `<name>-…` may be held back on purpose: it
  is named once on the thread and holds the DONE.
- **What is released is fixed at that move** (`internal/work/releasefixed.go`, table `item_release_branch`):
  the branches that were there, with their commits as far as the git host was read. A branch that comes
  later, one with other commits before the platform could ask, and one pushed again after a request
  carried it are named, not asked for, until the item is moved to VERIFIED anew. When the move could not
  read everything, a pass that finds a branch asks for it only if the ledger's row is not younger than the move.
- **The reading** (`internal/work/everywhere.go`): the git host is read in full at the move, for 20 seconds
  at most, by the passes until one could read everything, for a minute at most, and before a ticket's DONE.
  Archived repositories are left out. A repository that cannot be read holds the DONE.
- **Not twice**: a branch that a request carries, in any state that is no end (FAILED, CONFLICTED and
  REJECTED too), or whose commit is released, is not asked for. One replica at a time asks for an item, by a
  row with an end (`item_release`) and no connection held; qits-release puts a second ask on the open
  request. A withdrawn request holds, also after a push, and its holder is told, until the item is moved to
  VERIFIED anew. One withdrawn before the first move to VERIFIED holds at that move too, unless the one who
  makes the move withdrew it. qits-release names who did only where no reason was given: with a reason it holds.
  A branch that adds nothing to main and never had a request needs none.
- **A branch taken off its request** (qits-5549). The ledger's row stays, so the request itself is read: when it
  does not carry the branch, the branch is not on its way. Deleted, it is settled when main has the commit it
  was VERIFIED with; else it is named once to the holder and holds the DONE, as nothing shows that its work is on
  main. There again, it is judged like any other: main's commit pushed as that branch lets the ticket go on.
- **Branches of others** (qits-5549): `external/<id>` and `external/<id>-…`, in every project, are of a person or
  an ad-hoc agent. The platform never asks for their release. An unreleased one holds a ticket's DONE and is
  named once; one on a release request is waited for without a word; a deleted one holds nothing. Of an epic,
  which a person closes, they are not looked at.
- **The platform's name** (`qits-projects`) is on all it says of the release and of the phases, whoever moved the item.
- **What holds the release**: the tag `reserved for human`, a block, and a need that is not met, also for
  what an agent reported; but not the need that a branch is LIVE which this release asks for. The thread says so once, and the pass asks when it is over. For an item without an
  agent, what else is in the way goes to its holder and `@desk`, and a ticket with nothing to release is
  DONE some seconds later, not in the move: see "Closed soon".
- **An item that was VERIFIED before this** has no `release_due_at`: only what its agents reported is asked for,
  as before.
- **Branches in several projects** (qits-5428, `internal/work/acrossprojects.go`). A branch named
  `ticket/<id>` or `ticket/<id>-…` (`epic/…`) is the item's in every project. They are the ones its
  agents reported and, for those that no agent reports any more, the ones in qits-release's delivery
  ledger (`GET /release/api/branch-deliveries/family`, one read for all projects). `ReleaseVerified`
  is asked once for each project that has one: the item's own first, each project's wrapper last. No project
  waits for another. The ticket is DONE when nothing is left in any of them; the LIVE of a branch, in
  whichever repository, only has that looked at. A project, repository or ledger that cannot be read is
  "not known": the other projects are released, the ticket stays VERIFIED, and its thread names the
  project. Of an item whose release is not due, a ledger branch of another project that no agent reported is
  looked at, held and named, not asked for, as in the own project. An item whose branches are all in its own project costs that one
  read more in a pass.
- **What a ticket's DONE waits for** (qits-4802), besides its own release: an open release request of
  the project, in any repository and any state that is not an end (REJECTED is none), that carries
  `ticket/<id>` or `ticket/<id>-…`; and an agent of it, ACTIVE or OBSOLETE, that qits-workspaces reads as
  BUSY, as not having heard the platform's message, or as being started. An agent that idles, with or
  without a wait, that is stopped or removed, or whose activity is not known holds nothing. The
  ticket is looked at again when its agent has finished ("Closed soon"); an agent that sets VERIFIED itself is
  busy at that moment, so the ticket is never DONE in that move.

**Giving up a branch** (qits-5025, `internal/work/givenup.go`, table `given_up_branch`). `POST
/work/{qualifiedId}/given-up-branches` says that the work of one branch, `ticket/<id>` or
`ticket/<id>-…` in one repository, is never released. The git host deletes the branch and keeps its last
commit under `refs/qits/given-up/<branch>/<commit>`; the thread gets the reason and the two git commands
that take the branch back.

- **Who**: a person with `qits:admin`, an admin agent (`qits:admin-agent`, qits-5558), the agent that holds
  the item itself (not one above it), the desk that serves its project. It works in every status, DONE and DROPPED too.
- **The order**: no open release request carries the branch (a state this service does not know counts as
  open); the row is written, not confirmed (`kept_at` null); the git host deletes the branch at the commit
  that was read; it is asked whether it keeps the commit, since a git host from before qits-5025 answers
  204 and keeps nothing; the row is confirmed together with the comment. A row that is not confirmed shows
  nowhere and counts for nothing. The same request again completes a call that broke off, and so does the
  pass below once the row is five minutes old: in the name of who asked, and it deletes nothing. A branch
  that turns out not to be deleted stays, and the row goes.
- **Not kept**: a 502 `COMMIT_NOT_KEPT` and a comment name the commit, so that somebody who has it pushes
  it back within the git host's two weeks. A branch name the git host cannot be asked about is refused
  before anything is deleted.
- **It counts while the branch is gone**: `ReleaseVerified` takes such a branch as settled, also a
  withdrawn wrapper branch. Pushed again it is open work, in every status of the item: the row is marked
  as returned (`returned_kept_at` = `kept_at`), `givenUpBranches` of `GET /work/{qualifiedId}`, the
  release and `wrapper-closings` leave it out, and the thread says so. It is not deleted, as the clean-up
  below must know that somebody took the branch back. The kept commit stays too. Given up again, the row is
  the new one's.
- **How the return is noticed** (`internal/work/givenupsweep.go`): by the githost's `SCMPublishCommit`
  (consumer `projects-goservice-returned-branches`), also when the branch was released and deleted before
  the event is handled. The githost is asked only for a branch that has such a row. For a lost event a
  pass at start and every 5 minutes asks about 50 rows, those not asked about for the longest time; it
  cannot see a branch that came back and went again. A read of an item never asks the githost.

**Stale branches** (qits-5441, `internal/work/stalebranches.go`). `POST /work/stale-branches/sweep` with
`{"dryRun": true|false, "limit": 1..200}` (50 when left out) is for the platform's clean-up run; an admin and an admin agent may call it too. It gives
up, in the platform's name, every branch that belongs by its name to a ticket or epic (`ticket/<id>`,
`epic/<id>`, either with `-<suffix>`), in a repository of any project, when the item is DONE or DROPPED,
main lacks commits of the branch, and the newest of these is more than 14 days old.

- **What is not known for sure keeps the branch**; `kept` counts the branches that stay by reason, and
  `errors` names what could not be read. An epic with an item below it that is not DONE or DROPPED is
  open. A name that fits items of two projects is nobody's. An ACTIVE agent of any project on a branch
  of that name keeps it, whatever its repository, and so does an agent of the item that has not finished.
  A branch that an ACTIVE agent only pushed counts for 14 days after that push: a named agent lives for months.
- **The date** is the newest committer date of all commits that main lacks. The git host tells neither
  the author's date nor when a commit was pushed. A date ahead of this service's clock is young. A branch
  whose commits are all older than its item stays (a slug and its numbers can be used again), and so does
  one that was given up and is there again without a newer commit: somebody took it back. **An old commit
  that is pushed for the first time under a finished item's name counts as old.**
- **The removal** is that of giving up a branch, at the commit that was judged. The item is judged again
  in the transaction that writes the row. The row of a repository of another project than the item's
  says `<project>/<name>`.
- **The comment** with the way back is written on every thread, but without `EntityCommented` and without
  a turn: these would wake the holders, their agents and the declared waits for work that is over.
- **It ends** at its limit, or after 90 seconds, with `more: true`; a dry run has no limit. It ends with a
  502 `COMMIT_NOT_KEPT` at the first commit the git host does not keep. It ends with `more: true` and an
  error at the first removal the git host does not answer; the pass above, or a later sweep, completes that
  one, once its row is five minutes old. A second sweep at the same time is a 409 `SWEEP_RUNNING`.

**Across projects**: `needs`, `relatedTo` and `supersededBy` may name an item of any project, and each
is shown and sent with its own project's slug. The check for a cycle follows the needs through all
projects. Naming an item only reads it, so an agent may name one of a project it may not write. Parents,
the rank and ideas (`inspiredBy`, `enabledBy`) stay within one project.

**Needs that are no work items** (qits-5194, `internal/work/needs.go`, table `work_need_outside`). An
entry of `needs` is `{item, status}`, `{releaseRequest}`, `{repository, branch, project}` or `{at}`,
and each has a `state`: OPEN, MET or IMPOSSIBLE. A request is met at FINALIZED, a branch at LIVE,
also when that was so before the need was written. REJECTED, CONFLICTED and FAILED are OPEN. A
withdrawn request, a withdrawn branch and a branch deleted unreleased are IMPOSSIBLE, which is never
met; such a branch that is pushed again is OPEN again. An OBSOLETE request's need follows the
successor. What is MET stays MET. The state is always read from qits-release (and the githost),
never taken from an event: on the write, on `ReleaseRequestStateChanged` and `BranchDeliveryChanged`
(consumer `projects-goservice-outside-needs`), and by a sweep at start and every 10 minutes. A branch's
repository is named by project and name, and the stored name follows the githost's `RepositoryRenamed`
(consumer `projects-goservice-need-renames`). A read that fails says nothing and is repeated after a minute; at a write it is a 503. One timer sleeps
until the next date is due. `WorkNeedMet` is published for these needs too, with `kind` and what was
waited for. When the last need is met, or one can no longer be met, the platform comments on the
item, in the transaction of the state: the comment names the holder, and is a turn for an agent.
`@desk` is named when nobody holds the item, and for each need that can no longer be met.

**Needing an issue** (qits-5419): it is met at RESOLVED, which is the only status such a need may name. An
issue that is OBSOLETE is IMPOSSIBLE: the move to it writes a comment to the holder and `@desk` on each
open item that needs it, in the transaction of the move. An OBSOLETE issue cannot be needed anew. An issue
itself needs nothing. When the last need of a returned item is met, `@desk` hears of it, as nobody holds it.

**Closed soon** (qits-5572, `internal/work/closesoon.go`). A VERIFIED ticket is DONE some seconds after the
last thing that held it. What may have ended a hold asks for a check of the ticket
(`Deps.CheckVerifiedSoon`, in memory, one time per ticket), and a loop of its own runs what is due, four at
once. A check is the regular pass's look at one ticket, so the rules are the same and in one place, and the
hold on the item's release has only one of them close it; a check that finds it held comes again every 5
seconds, 12 times at most. Nothing, the regular pass included, closes a ticket earlier than 10 seconds after
its latest move to VERIFIED, as a commit made just before it reaches the git host some seconds later
(qits-5620); what looks earlier asks for a check at that time. These ask for one:

- the move to VERIFIED of a ticket that has nothing left to release;
- a branch `ticket/<id>`, `external/<id>`, or one of them with `-…`, that is `LIVE` in any repository of any
  project: consumer `projects-goservice-wrapper-endings` on qits-release's `BranchDeliveryChanged`;
- the ticket's agent that is not busy any more: consumer `projects-goservice-finished-agents` on
  qits-workspaces' `AgentActivityChanged`;
- the giving up of a branch of it.

The listeners start at the head of the log. The regular pass, 30 seconds after a start and then every 10
minutes, is the floor under all of it: it closes what an event or a restart lost.

**Seams.**

- `app.Turner` (`Turn`): qits-workspaces' `POST /workspaces/api/agent-dispatches/delivery`, to tell the agent of a dropped
  item to stop.
- **The answers of qits-workspaces are read by readable ids** (qits-4913, `internal/workspaces/readable.go`):
  an agent's item by its qualified id, a repository by its name within the item's project, a project by
  its slug. An answer without the readable one is read by
  the technical one, with a warning, until qits-4915 drops those. What is stored, and what this API
  answers, keeps its ids: they are looked up here. An agent that names another item than it was asked
  for is a warning, and keeps a ticket from DONE.
- **qits-workspaces is asked and told by readable ids** (qits-4936): an item by its qualified id
  (`workspaces.Item`), a project by its slug, also in the statement of a project's agents. An item goes
  by its technical id only while its project's slug cannot be read. The wrapper repository
  of that statement goes by its project's slug and its name. Still technical: an agent's id, and a
  refinement room's number as its token's context. A refusal (400, 404), a 503 and an answer without its list are "not known", never "no agent": a ticket stays open and its slot taken.
- `app.ReleaseRequests`: what Java read from its own release tables. Unset, the VERIFIED path says
  nothing (as Java with no agent lookup) and the other reads answer `app.ErrUnknown`, which says
  nothing either. To connect qits-release, it must answer these calls:
  - `ReleaseVerified(item)`: ask for the release of a VERIFIED item's branches (Java
    `PhaseAdvance.releaseAgentBranches` from the scope on). The item carries its id, qualified id,
    archetype, project (id and slug), the project's repositories (id and name), wrapper repository and
    branch, the in-scope branches its agents pushed, the
    out-of-scope ones, the given-up ones (settled while they are gone), and the requester (the mover, else `ticket-lifecycle`). `internal/releases`
    adds the wrapper's in-scope branches the githost lists and the branches of the item's name in
    the delivery ledger, which it only looks at. It asks for the branches that no request carries
    and whose commit is not released (the githost's `sha` against `headSha` of the request that
    ended; a branch with `ahead` 0 has nothing new), the wrapper's last; the
    periodic pass (`Again`) does not open a withdrawn request again. It answers the sentence for the
    thread, why branches are held, and whether nothing is left to release.
    An item with branches in several projects is asked for once in each: `InProject` then has the
    sentences name the project.
  - `ItemBranches(wrapper branch)`: the item's branches in every project, as the delivery ledger names
    them. A qits-release without this read answers a 404: not known, so no ticket is DONE.
  - `OpenCarrying(repository, branch)`: the qualified id of the open (not FINALIZED) request of the
    repository naming the branch as a source; "" for none.
  - `WrapperEnded(project, its slug, wrapper repository, branch)`: how the wrapper request carrying the
    ticket's branch ended: `FINALIZED`, `EMPTY`, `DELETED_MERGED`, `NO_BRANCH` (after Java's 15
    minutes of grace) or "", with the request's qualified id, the version and the deleted head.
    `internal/releases` reads the wrapper's ledger row first (`GET /release/api/branch-deliveries`
    with `branch`, `project` and `repository`): `LIVE` is `FINALIZED`, `WITHDRAWN` with its request
    withdrawn as the empty wrapper is `EMPTY`, and any other row has not ended; only with no row do
    the repository's requests and the githost's branches decide.
  - `WrapperRow(project, wrapper repository, branch)`: that ledger row and the request it names
    (`GET /release/api/projects/{projectId}/release-requests/{ref}`), for the wrapper-closings read
    (`GET /projects/{project}/wrapper-closings`, qits-3873). Its verdict is `app.WrapperRow`'s
    `Ended` and `RowEnded`, the rules `WrapperEnded` closes by; any qits-release failure fails the
    whole read with a 502 (503 when unset) rather than answer a verdict it does not know.
  qits-release reads work-item status through `GET /work/{qualifiedId}` (admits `qits:system`), and
  writes comments, tickets and status moves through the work APIs.
- The githost calls (the wrapper's id, a branch's repository, giving up a branch) through `app.Deps.Githost`: a project by
  its slug, a repository by the project's slug and its name together (qits-4951). A repository goes by
  its id only when the project's list does not hold it, or holds it without a name. The ids of the
  rows stay the stored ones, and the ones qits-release is asked by.
- A thing is missing only when its service's 404 names it by a code (qits-4626): the githost's
  `no-such-rev` and `no-such-path` of a file, `no-such-repository` of a repository's id and
  `no-such-project` of a removal (when it also lists no repository of the project's id), qits-release's
  `NO_SUCH_RELEASE_REQUEST`, qits-idp's `not_found`. Any other 404 is a failure and changes nothing.
  So are, of the githost, an empty list of a project's repositories and a branch list whose
  repository's name leads nowhere: no ticket is DONE on them.
  When a VERIFIED item's branches or their repositories cannot be read, they are asked for three
  times, then the thread says that no release was asked for; no later pass asks for it.

**Not ported, by choice:**

- Everything release-side Java did in this service: the approval and withdrawal comments, the
  unattended-gate tickets, the branch listing on the githost, the released-branch workspace
  cleanup. qits-release does them through the work APIs.

## Who may do what

- **A caller proves itself with an idp bearer** (`Authorization: Bearer`), checked by
  qits-integrations-golib `auth`.
- **Each route admits the roles its Java controller names**: the method's `@RolesAllowed`, else the
  class's.
- **`qits:system` may use every API** (owner ruling, qits-3092).
- **The desk's own doors bind every caller but `qits:admin`, `qits:admin-agent` and `qits:system`
  to its token's project** (`access.RequireCallerProject`, as Java since qits-3454): the
  prompt and agent APIs and the desk triggers read. An
  agent and a `qits:desk-admin` token reach only their own project, the platform's delivery desk
  (above) every one; the project is read first, so an unknown id is a 404 before another project's 403.
  An agent whose token names no project reads there in every project.
- **An agent whose token names a project** writes only there (`access.RequireProject`).
- **An agent whose token names no project** (qits-5427) has no `project` claim (absent, null or blank),
  `qits:agent` without `qits:admin`, `qits:admin-agent` and `qits:system`, and one of the `context_kind`s
  `workspace`, `workspace-admin`, `project-agent`, `named-agent`, `refinement`, `desk-session`
  (`caller.IsFreeAgent`). In every project it reads, comments, adds images and creates items. A new
  item stands below no parent, or below one that it or nobody holds. It writes no idea and no
  project-level setting.
  - It **changes** only the items it holds (`access.Items`): the item, or one above it, is assigned to
    it by its id. A refinement room holds the item its `entity` claim names and what is below it. The
    holder is read again, and locked, in the transaction that writes.
  - It **takes** an epic or a ticket that nobody holds with a `PATCH` that states only the assignee,
    itself.
  - **Its id** is the claim `agent`. A `project-agent` token without it is judged by `agent_id`, and only
    while qits-workspaces knows that id as an `ACTIVE` agent of the kind `STANDING`; when it does not
    answer, the write is a 503. Of a `project-agent` that has `agent` the same is asked. A token whose
    `agent` and `agent_id` differ gets nothing of this. Other kinds hold no item by an id.
  - It **schedules** an item it holds as an agent of the item's project does: an ad-hoc agent always, a
    project agent while the item's project sets `start_refined`.
  - A `named-agent` is known by its token's subject in every project and pitches in every project.
- **An admin agent** (`qits:admin-agent`) is the equal of a person with `qits:admin` (owner, 2026-12-27, qits-5558;
  `mover.adminAgent`): it schedules any item, its own too, closes a parent or a condition to DONE, settles and edits
  issues, gives up branches and deletes images, in every project. Every record names it by its token's subject, as it
  names any agent, and a pre-approval it gave is shown as "An admin agent (<name>)", with the start of its id when the
  name is not known. An issue it resolves meets the needs on it, and the desk and the holder of each waiting item are told
  "resolved by an admin agent (<name>)": `changedByName` of that `EntityTransitioned` and `authorName` of its comments on
  an issue say so. It must give the one-line reason that a person may leave out.
- **The platform's UI builder** (qits-5404) works on the screens of every project with a token whose `project` claim
  is the id of `qits` (`caller.IsPlatformNamedAgent`): `qits:agent` without a wider role and without
  `qits:desk` and `qits:desk-admin`, of the `context_kind` `named-agent`. In every project it reads, comments, adds
  images and creates items below no parent, and it lists, makes, versions and archives its pitches as
  `ui-builder`. It changes the items of its own project only. While the project `qits` cannot be read, it
  has the rights of its own project only, as a named agent of any other project always has.

## Direct ingress (qits-3260)

With `tls: wildcard` in `.config/qits/deployments.yml` the deployer hands the service the platform
certificate (`QITS_TLS_CERT_FILE`, `QITS_TLS_KEY_FILE`) and its names (`QITS_SERVED_HOSTS`). With
both files set, the service does what the edge did in front of it (qits-integrations-golib
`tlsserve`, `auth.Normalizer`, `cors`; `internal/ingress`):

- **TLS on 443**, HTTP/2 offered. A TLS request for a name not in `QITS_SERVED_HOSTS` gets 421.
  Port 8080 stays and serves everything: the edge still proxies there until `ingress: direct`.
- **The gate**, on 443 and on 8080. Every credential form arrives at the routes as
  `Authorization: Bearer <JWT>`: Bearer JWT is checked offline; Bearer or Basic `qits_tok_` (an
  agent's or a CI run's token) is introspected at idp with the service's own
  client; a Basic client id and secret is spent at idp. A browser WebSocket's bearer subprotocol is
  taken from a page under the domain or a loopback page. A refusal is 401 with a Bearer and a Basic
  challenge; idp out of reach is 503 with `Retry-After`. `X-Qits-*` headers pass only with a
  `qits:system` JWT. The rules under "Who may do what" still apply behind the gate.
- **Open without a credential**: only `/projects/q/health`, `/live`, `/ready` and `/started`
  (exact paths), as at the edge. The API document needs a credential, as at the edge.
- **CORS** with the edge's rules: https pages under `QITS_DOMAIN` with credentials, loopback pages
  without; a preflight is answered before the gate.

Without the certificate nothing of this is on, and the service behaves as before. One certificate
file without the other stops the start. Settings turn parts off without a release:
`QITS_INGRESS_TLS_ENABLED=false` (all of it), `QITS_INGRESS_AUTH_ENABLED=false` (the gate),
`QITS_INGRESS_CORS_ENABLED=false`. `ingress_test.go` runs the whole service from its environment
and takes each caller's credential form through the gate on both ports.

## Configuration

| Variable | Meaning |
|---|---|
| `QITS_RESOURCE_DB_*` | Required. The service's own database. |
| `QITS_RESOURCE_EVENTSTREAM_*` | Required. The eventstream outbox's database. |
| `QITS_RESOURCE_IDP_URL`, `_CLIENT_ID`, `_CLIENT_SECRET` | Required (the URL, or `QITS_DOMAIN`). The service's idp client; it also gets the service's own token. |
| `QITS_HTTP_ADDR`, `QITS_HTTPS_ADDR` | The plain and the TLS listen address. Default `:8080` and `:443`. |
| `QITS_TLS_CERT_FILE`, `QITS_TLS_KEY_FILE`, `QITS_SERVED_HOSTS` | Set by the deployer for `tls: wildcard`: see "Direct ingress". |
| `QITS_INGRESS_TLS_ENABLED`, `QITS_INGRESS_AUTH_ENABLED`, `QITS_INGRESS_CORS_ENABLED` | Turn parts of direct ingress off. Default `true`. |
| `QITS_PROJECTS_DB_RETRY_DEADLINE` | How long a database call waits out a database that is not there yet. Default `15s`; `15S` and `PT15S` work too. |
| `QITS_TELEMETRY_ENDPOINT` | Where telemetry goes. Without it (and without `QITS_DOMAIN`) the service exports nothing. |
| `QITS_PROJECTS_PUBLIC_URL` | This service's public origin, which the URLs of the image store and of a dossier's figures name. Default `https://projects.qits.<QITS_DOMAIN>`; without either the start stops. |
| `QITS_PROJECTS_DEPLOYMENTS_URL` | qits-deployments' origin, asked for the held deployments. Default `https://deployments.qits.<QITS_DOMAIN>`; without either the start stops. |
| `QITS_PROJECTS_NODES_URL` | The nodes control service's API. Default `https://nodes.<QITS_DOMAIN>`; without either, or while it does not answer, a suggested direct connection is told unchecked, and the desk's opening says that it could not read the nodes in maintenance. |
| `QITS_PROJECTS_DESK_SWEEP_INTERVAL` | How often the keeper runs. Default `1m`. |
| `QITS_PROJECTS_ORPHANED_WORK_SWEEP_INTERVAL` | How often the sweep looks for work whose holder is gone. Default `5m`. |
| `QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL`, `_GIVE_UP`, `_CONFIRM_WITHIN`, `_IDLE_WITHIN` | The desk triggers: how often the sweep looks for what a lost signal left, how long the desk may refuse a message, how long a desk that shows no turn after a message holds the next one up, how long an idle desk may leave a message untaken before an issue is filed. Defaults `30s`, `4h`, `60s`, `3m`. |
| `QITS_PROJECTS_AGENT_IMAGE_REPO`, `_VERSION` | The desk image, reported by `/pins`. |
| `QITS_PROJECTS_REFINEMENT_IMAGE_REPO`, `_VERSION` | The refinement image, reported by `/pins`. |
| `QITS_PROJECTS_AGENT_IDLE_TIMEOUT` | How long a use keeps a desk, a room or an agent wanted. Default `4h`; zero or less turns the idle rule off (a use keeps it wanted for good), as in Java. |
| `QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT` | How long the UI builder runs on after its last use. Default `1h`; zero or less keeps it running for as long as its desk. |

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
- `internal/api` tests the role check of every operation alone: no bearer 401, a wrong role 403, each named
  role and `qits:system` let in. It also checks that no release-request or repository route is here.
- `run_test.go` tests the start: it refuses without each required setting, and serves and stops.
- The schema is `migrations/V<NNNN>__<name>.sql`, applied at start. Never edit an applied
  migration.
- The contract tests link libpact_ffi (CGO); see qits-integrations-golib's README.

## Contracts

This service publishes its own contracts (qits-3398). They are declared in
`.config/qits/release.yml` and checked by qits-integrations-golib's `contracts` package from
`internal/contracts`:

- **The consumers' pacts.** `provider: qits-projects-goservice`. `TestConsumerPacts` verifies the
  pacts the consumers published, for every deployed and rollback version, the interactions of the
  served operations only. Until every consumer has moved its pacts to this name, the pacts they
  published for the retired Java service are verified too: `former-providers:
  [qits-projects-service]`. The release fetches both; a local run needs the signed-in `qits` CLI,
  or `QITS_DEPLOYED_PACTS_DIR`. No pact is pinned here. Drop `former-providers` once no deployed
  consumer has a pact for `qits-projects-service`.
- **The golden masters**, `golden-masters/`. `TestGoldenMasters` (`golden_test.go`) replays each
  recorded interaction: the request, as the recorded caller (the person `dev` with `qits:admin`
  and `qits:system`), in its provider state (`states_test.go`), and compares the answer and the
  published events, names and payloads: `<state>/<operationId>.<Event>.json`, from which a consumer
  builds the pact of its listener (qits-5244). The set started as the Java
  recordings of the served operations. A release publishes it as
  `eu.wohlben.qits:qits-projects-goservice-golden-masters`,
  `@qits/projects-goservice-golden-masters` and the Go module
  `qits.<domain>/qits-projects-goservice-golden-masters`, each only when it changed.
- **The OpenAPI document**, `docs/openapi.yml`: the Java document without the release and
  repository operations. Served at `/projects/q/openapi` and published as
  `@apidocs/qits-projects-goservice`. `TestOpenAPI` holds it to the routes; qits-release's
  golden-master coverage check holds every operation in it to a golden master.
- **The entity docs**: `docs/entities.json` and `docs/database/projects.md`, written from the
  migrations and the sqlc models by `TestEntityExposure` and `TestEntityDiagram`
  (`entitydocs_test.go`). A new table needs its marking there.
- **This service's own pacts.** The idp calls of `auth` and the publish of `eventstream` are the
  libraries'. The user list of qits-idp (`internal/assignees`) has its own pact, written from
  qits-idp's Go golden masters. The workspace capacity read (`internal/systemleases`) binds
  qits-workspaces' golden masters (`workspaces_pact_test.go`). The held deployments
  (`internal/deployments`, `deployments_pact_test.go`) have a row (qits-5515), and so has the maintenance of the nodes
  (`internal/nodescontrol`, `nodescontrol_pact_test.go`, nodes-144). Of the githost, qits-release (`missing_pact_test.go`) and qits-workspaces
  (`workspaces_pact_test.go`) the pacts bind the answers a decision hangs on, and every id read
  that a recording holds (qits-4870); of qits-workspaces only the readable ones, of the githost a
  repository's own id beside its name and its project's slug. `TestOwnPacts` writes `pacts/`; `TestEveryCallHasAPact` fails
  on a call site no pact covers.

Write the golden masters, the entity docs and the pacts again with
`QITS_GOLDEN_UPDATE=true go test ./internal/contracts/`, and review the diff.

## Every Java route, and where it goes

"here" is this service, with the feature that implements the route. "mixed" routes stay here but
also touch repositories.

| Java controller | Method | Path | operationId | Roles | Where |
|---|---|---|---|---|---|
| AgentCapabilityController | GET | `/projects/api/agent-capabilities` | getAgentCapabilities | admin, admin-agent, desk-admin, system, agent | here, qits-3394 |
| AgentConfigurationController | GET | `/projects/api/agent-configuration` | getAgentConfiguration | admin, admin-agent, desk-admin, system, agent | here, qits-3394 |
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
| ProjectController | POST | `/projects/api/projects` | createProject | admin, admin-agent, desk (the platform's only) | here, qits-3390, mixed |
| ProjectController | GET | `/projects/api/projects/{id}` | getProject | admin, admin-agent, desk-admin, agent | here, qits-3390 |
| ProjectController | GET | `/projects/api/projects/{projectId}/delivery` | getProjectDelivery | admin, admin-agent, desk-admin, system, agent | here, qits-3390 |
| ProjectController | GET | `/projects/api/projects` | listProjects | admin, admin-agent, desk-admin, system, agent | here, qits-3390 |
| ProjectController | PUT | `/projects/api/projects/{id}` | updateProject | admin, admin-agent, desk-admin, desk | here, qits-3390 |
| ProjectController | POST | `/projects/api/projects/{projectId}/reconcile` | reconcileProject | admin, admin-agent, desk-admin, desk | here, qits-3390 |
| ProjectController | DELETE | `/projects/api/projects/{id}` | deleteProject | admin, admin-agent | here, qits-3390, mixed |
| ProjectController | GET | `/projects/api/projects/{projectId}/repositories` | listProjectRepositories | admin, admin-agent, desk-admin, system, agent | githost (qits-3368) |
| ProjectController | GET | `/projects/api/projects/{projectId}/repositories/by-name/{repoName}` | resolveRepositoryName | system, agent | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories` | createProjectRepository | admin, admin-agent, desk-admin, agent | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories/adopt` | adoptRepository | system | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories/backup-sync` | backupSyncProject | admin, admin-agent | githost (qits-3368) |
| ProjectController | POST | `/projects/api/projects/{projectId}/repositories/reconcile` | reconcileProjectRepositories | admin, admin-agent, desk-admin, desk | githost (qits-3368) |
| ProjectDeskTriggersController | GET | `/projects/api/projects/{projectId}/desk-opening` | getDeskOpening | admin, admin-agent, desk-admin, system, agent | here, qits-5515 |
| ProjectDeskTriggersController | GET | `/projects/api/projects/{projectId}/desk-triggers` | listDeskTriggerMessages | admin, admin-agent, desk-admin, system, agent | here, qits-3395 |
| (new) | GET | `/projects/api/live` | streamLive | admin, admin-agent, desk-admin, agent (rooms only) | here, qits-5603 |
| ProjectEventsController | GET | `/projects/api/projects/{projectId}/events` | streamProjectEvents | admin, admin-agent, desk-admin, agent | here, qits-3390 |
| ProjectFrontDeskController | POST | `/projects/api/projects/{projectId}/front-desk/prompt` | promptFrontDesk | admin, admin-agent, desk-admin | here, qits-3395 |
| (new) | GET | `/projects/api/projects/{projectId}/front-desk/conversation` | getFrontDeskConversation | admin, admin-agent, desk-admin, system, agent | here, qits-5513 |
| (new) | POST | `/projects/api/projects/{projectId}/front-desk/conversation` | requestNewFrontDeskConversation | admin, admin-agent, desk-admin | here, qits-5513 |
| (new) | DELETE | `/projects/api/projects/{projectId}/front-desk/conversation` | cancelNewFrontDeskConversation | admin, admin-agent, desk-admin | here, qits-5513 |
| (new) | PUT | `/projects/api/projects/{projectId}/front-desk/harness` | chooseFrontDeskHarness | admin, admin-agent, desk-admin | here, qits-5859 |
| ProjectFrontDeskController | GET | `/projects/api/projects/{projectId}/front-desk/last-answer` | getFrontDeskLastAnswer | admin, admin-agent, desk-admin | here, qits-3395 |
| ProjectRefinementsController | GET | `/projects/api/projects/{projectId}/refinements` | listProjectRefinements | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| ProjectRefinementsController | GET | `/projects/api/refinements` (`?project=`) | listRefinements | admin, admin-agent, desk-admin, agent | here, qits-5418 |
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
| WorkRefinementController | POST | `/projects/api/work/{qualifiedId}/refinement` | startWorkRefinement | admin, admin-agent, desk-admin, desk | here, qits-3393 |
| WorkRefinementController | GET | `/projects/api/work/{qualifiedId}/refinement` | getWorkRefinement | admin, admin-agent, desk-admin, agent | here, qits-3393 |
| WorkWorkspacesController | GET | `/projects/api/work/{qualifiedId}/workspaces` | listWorkWorkspaces | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WrapperClosingsController | GET | `/projects/api/projects/{project}/wrapper-closings` | listWrapperClosings | admin, admin-agent, desk-admin, system, agent | here, qits-3873 |
| WrapperClosingsController | GET | `/projects/api/wrapper-closings` | listAllWrapperClosings | admin, admin-agent, desk-admin, system, agent | here, qits-5892: of all projects, or of each `project` |
| IdeaController | GET | `/projects/api/ideas` | listIdeas | admin, admin-agent, desk-admin, agent, system | here, qits-3392 |
| IdeaController | GET | `/projects/api/ideas/{id}` | getIdea | admin, admin-agent, desk-admin, agent, system | here, qits-3392 |
| IdeaController | POST | `/projects/api/ideas` | createIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | PATCH | `/projects/api/ideas/{id}` | patchIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | PUT | `/projects/api/ideas/{id}/priority` | reprioritizeIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | POST | `/projects/api/ideas/{id}/archive` | archiveIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| IdeaController | POST | `/projects/api/ideas/{id}/unarchive` | unarchiveIdea | admin, admin-agent, desk-admin, desk | here, qits-3392 |
| ProjectWorkController | GET | `/projects/api/projects/{project}/work` | listProjectWork | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| ProjectWorkController | GET | `/projects/api/projects/{project}/work/briefs` | listProjectWorkBriefs | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| ProjectWorkController | GET | `/projects/api/projects/{project}/work/orphaned` | listOrphanedWork | admin, admin-agent, desk-admin, system, agent | here, qits-5036 |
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
| WorkController | GET | `/projects/api/work` | listWork | admin, admin-agent, desk-admin, system, agent | here, qits-5417: the work of all projects; needs `archetype`, `status` or `assigneeId`; newest first; at most 200 and `truncated` when that left some out, but all of an `assigneeId`; `project`, repeated, narrows it, and `order=tree` answers these projects' lists as one, whole (qits-5892) |
| WorkController | GET | `/projects/api/work/orphaned` | listAllOrphanedWork | admin, admin-agent, desk-admin, system, agent | here, qits-5892: of all projects, or of each `project` |
| WorkController | POST | `/projects/api/work` | createWork | admin, admin-agent, desk-admin, agent, system, desk | here, qits-3391 |
| WorkController | PUT | `/projects/api/work/{qualifiedId}` | putWork | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkController | PATCH | `/projects/api/work/{qualifiedId}` | patchWork | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkController | PUT | `/projects/api/work/{qualifiedId}/priority` | reprioritizeWork | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkController | POST | `/projects/api/work/transition` | transitionWork | admin, admin-agent, desk-admin, agent | here, qits-3391 |
| WorkController | POST | `/projects/api/work/{qualifiedId}/status` | setWorkStatus | admin, admin-agent, desk-admin, agent, system, desk | here, qits-3391 |
| WorkController | POST | `/projects/api/work/{qualifiedId}/blocked` | setWorkBlocked | admin, admin-agent, desk-admin, agent, system | here, qits-3391 |
| WorkController | POST | `/projects/api/work/{qualifiedId}/given-up-branches` | giveUpWorkBranch | admin, admin-agent, desk, agent | here, qits-5025 |
| WorkController | POST | `/projects/api/work/stale-branches/sweep` | sweepStaleBranches | admin, admin-agent, system | here, qits-5441 |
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
| RemoteLoginTerminalSocket | WS | `/projects/api/repositories/{repoId}/remote-login` |  | admin, admin-agent | githost (qits-3368) |
