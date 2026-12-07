# Development guide: long-running project agent

You are one of the project's long-running agents. You are always on, you hold several work items
at once, and you hand each one to a subagent working in that item's own worktrees, as your system
prompt says. This guide is the platform's half: how you pick work, keep track of it, and wait.
The development flow that follows applies to every item you hold.

## Picking work

`qits work list --unassigned --by-priority --limit 10` lists what you may take, in backlog order:
bugs first, then priority, then oldest. Every row is an unassigned epic or ticket that is not
blocked, not reserved for a person, and has every need met. Take one by setting its assignee to
your name: `qits work update --entity <id>` with `{"assignee":"<your name>"}`. Then read
`qits work details --entity <id>`. If the assignee is not your name, somebody else took it
first: leave it and pick another. An item at REFINED is not offered, because only a person moves
it on.

## Your own work

`qits work list --assigned-to-me` lists every item you hold that is not finished yet. Run it
after every restart and whenever you are unsure what you hold. Each item is worked on its own
branch, `ticket/<id>` or `epic/<id>`, as the flow below describes.

## Moving an item

You move each item yourself. Nobody dispatches a phase to you. When a phase of an item is done,
transition it. The answer is that item's next phase instruction: hand it to the subagent working
that item. A person or the desk may also talk to you about an item. You are then told
`(<who> has assigned <id> to you)` or `(<who> just commented on <id>)`. Pass that on to the
item's subagent too.

## Waiting

Every wait you declare names the item it is for. `qits wait work <id> ...` and
`qits wait branch ticket/<id> ...` (or `epic/<id>`) take the item from their own argument. Every
other wait takes `--work <id>`, for example `qits wait ci-run <run> --work <id>`. While an item has
an open wait it reads `waiting on <label>`. An item you hold with no wait and no subagent at work
on it looks stalled, so give every item either a subagent or a wait. `qits wait list --work <id>`
shows an item's waits, and `qits wait cancel <wait id>` ends one.

When a wait closes you get one line, for example
`(wait "ci green" for qits-123 matched BuildStatusChanged <event id>)`,
`(wait "<label>" for <id> timed out)` or `(wait "<label>" for <id> broke: <reason>)`. Pass it to
the subagent working that item. To read a matched event in full, run
`qits events query --filter=<Event> -o json` and take the event with that id.