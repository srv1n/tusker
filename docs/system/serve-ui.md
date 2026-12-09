---
title: "Serve UI"
subject: serve-ui
part_of: overview
status: canonical
describes: [internal/serve, cmd/tusker/serve_command.go, cmd/tusker/serve_actions.go]
read_when: "Changing the local HTTP service, web routes, or the embedded browser app."
skip_when: "You need CLI commands or durable record rules rather than the served interface."
---

# Serve UI

Serve is a local HTTP service and embedded web app. It reads repository tracker
state and the shared runtime store.

## Service

The default project policy binds Serve to `127.0.0.1:7420`. The service returns
the embedded web files and an unversioned `/api` surface. Read endpoints cover
projects, tasks, epics, waves, gates, evidence, documents, runs, executions,
wave review, and diagnostics.

Mutations use guarded handlers. The service checks method, origin, content
type, mutation capability, project identity, and operator identity where the
action needs them. The UI must show a typed refusal.

`/api/stream` sends change events. The browser uses them to invalidate cached
queries.

## Current web routes

Wave views show the authored expected outcome separately from the derived completion result. Task detail labels evidence as available, missing, kept, or expired; only available safe targets expose an Open action. Evidence presence never creates or satisfies a human gate.

- Inbox: `/p/<project>/`: everything waiting on you, one plain line per item
  saying what to do (gates, agent questions, permissions, rework, failed runs,
  tasks in review, open escalations), then what is in flight and what landed
  today. The sidebar badge counts the same list.
- Work: `/p/<project>/now` (Now, the default), `/p/<project>/waves` (grouped
  Waves) and `/p/<project>/tasks` (Board). Now lists the tasks in flight with
  the evidence for each, what needs you, what landed in the last day, then the
  active epics and waves; `/p/<project>/now/<epic|wave>` is one unit in
  dependency order. `tusker now` prints the same view.
- Cross-project Today: `/today`
- Wave flow/results: `/p/<project>/waves/<wave>`
- Full task detail: `/p/<project>/tasks/<task>`
- Operations: `/p/<project>/diagnostics`
- Execution Operations: `/p/<project>/diagnostics/executions`, including the
  Processes section: every Tusker process on the machine with its state,
  runtime, last sign of life, owner, PID and process group, a Stop action that
  stops the whole group only when its identity matches, and processes stopped
  in the last 24 hours with their reason
- Task and tracker documents: `/p/<project>/docs`
- System knowledge: `/p/<project>/knowledge`
- Project settings: `/p/<project>/settings`, including Process limits: the
  check silence limit (default 10 minutes) and the agent silence flag (default
  20 minutes)

The TypeScript source is the web source authority. `internal/serve/ui/dist/` is
a generated embed. Rebuild it after a web source change.

### In flight

A task that is not closed and not in review is in flight when any of these hold,
strongest first: a live run lease, status `in_progress`, or a `tusker start`
claim younger than a day; a commit within `lifecycle.active_hours` (default 12)
on a local branch whose subject names the task or on a branch named for it
(`dpr-0014c` maps to `DPR-T-0014`); a linked worktree on such a branch with
commits not on the default branch, touched within the window; or the task file
uncommitted and edited within the window, or its `updated_at` within the window
by someone other than a maintenance actor (tidy, archive, digest, daemon).
Agents need not report anything. "Landed today" is tasks closed in the last 24
hours plus default-branch merges (subject, branch name, or a merged commit
leading with the ID) and default-branch commits leading with a task ID. The
repository is read with at most five read-only git calls (`--no-optional-locks`,
no call per task), cached ten seconds per repo. Source: `cmd/tusker/inflight.go`,
`cmd/tusker/now_needs.go`.

Work › Now is tabs, not one long page: In flight | Needs you | Landed today |
Epics & waves, each with its count, default In flight, the choice in `?tab=`.
The Inbox tabs needs by kind: Your action (gates, questions, permissions,
rework, failed runs) | Review | Escalations | All, default Your action. Needs
group one row per task and kind, with each gate as a nested line. A review
untouched for `lifecycle.dormant_days` (default 14), and an open escalation not
seen for that long, is dormant: listed only behind the "N dormant" link, never
dismissed, and left out of the badge, which counts live rows (`needsYouLive`).

### Ticket slide-over

Every task row (Inbox, In flight, Landed today, Needs you, epic pages, board,
wave members and graph nodes) opens the ticket on click anywhere on the row or
Enter, in the one `TaskInspector` sliding in from the right, with the screen's
reason on top (in-flight evidence, landing, what each gate needs) and "Open
full page". The open ticket is `?task=ID` on the project route, so back,
forward and reload keep it. Up/Down or j/k move to the next row on screen while
it is open; Esc or a click outside closes it. Source:
`internal/serve/ui/src/features/workbench/inspector/taskPanel.tsx`.

The Work surface uses live project, wave, task and run reads. Start readiness,
durable tags and stage-specific transport identity remain unavailable until the
Serve API exposes authoritative contracts; the UI does not infer or persist them.

## Compact project navigation

The full-window shell uses one horizontally scrolling project strip below the
top bar. Every project checked under Settings → All Projects appears once;
hidden and unhealthy registrations remain listed there. Visibility does not
change automation or registration. Pinned projects lead in saved pin
order, while unpinned projects use most-recent project switches on the next
shell mount and remain stable during that mount. Switching a project restores
its last valid internal route, including known checkout aliases. Invalid,
external, cross-project or removed routes fall back to that project's Work
surface without changing project identity. Older navigation records migrate in
place, preserving routes and opaque view state; unavailable local storage only
disables persistence, not navigation.

The strip keeps native horizontal overflow, keyboard focus reveal and compact
previous/next controls at overflow edges. Add project and project refresh stay
available as secondary controls, and the selected project exposes Work,
Documents, project Settings and the existing Plan, Board, Trains and
Diagnostics destinations. Global Search and App Settings plus project Settings
are icon-only controls with accessible names and tooltips. Global routes clear
project-current styling and hide project-local navigation. The embedded
`/panel?shell=1` route keeps its compact triage shell and does not receive the
desktop strip.

The source authority is `internal/serve/ui/src/features/workbench/navigation/`
and `internal/serve/ui/src/routes/__root.tsx`; the generated embed under
`internal/serve/ui/dist/` is rebuilt after source changes. The focused evidence
for this surface is recorded in
[`docs/reports/project-strip/report.md`](../reports/project-strip/report.md).

## Model settings

`GET /api/models` returns the same versioned effective configuration as
`tusker models`: profile definitions, three level/lane mappings, field
provenance, override state and a revision. `POST /api/models` accepts `set`,
`reset`, `profile-set`, `profile-disable`, `profile-enable`, or `profile-remove`;
every write uses the shared validator and rejects a stale revision. Profile
actions write only the global config (their scope defaults to `global`; `project`
is rejected), so the project Models screen edits tier mappings only. The response
includes profile states, reference summaries, and reference-check completeness.
`GET /api/models/catalog` exposes the installed-harness catalog. Append
`?refresh=1` only for an explicit metadata refresh; it refreshes discovery and
never starts a model turn.
Run responses expose only recorded profile, harness, model and effort values;
missing execution identity stays empty.
`POST /api/tasks/<task-id>/route` writes optional work/review tiers and
worker/reviewer profile overrides with the task's current revision. It affects
future dispatch only; active attempts keep their recorded identity.

Global Settings exposes this contract as **Agents**, with separate **Profiles**
and **Tiers** views. Profiles show only a readable name, model/effort/access,
eligibility, and test state; editing exposes the full configuration. A saved
profile can be checked or explicitly live-tested by stable profile ID, so the
conformance report binds its actual model, effort, access and transport.
Tier rows select only enabled eligible profiles; the first is primary and later
entries are explicit fallbacks. Project Settings labels inherited values and can
override or reset a lane without changing another project's defaults. The former
global Permissions placeholder is not an enforcement surface: access belongs to
the profile and independent project/system authorization still applies.

The profile access contract is resolved before execution and is retained with the
run identity. Native routes compile the supported workspace, network, write,
shell, and approval controls into their CLI invocation; a required control that
the selected route cannot express blocks the run rather than silently falling
back. Muse profiles use `muse exec --json`. MSP supplies catalog discovery and is
not an ACP execution route. The no-spend setup check can prove route,
installed executable metadata, and provider-free fixtures; it does not qualify a
paid or live model turn.

## Task state

Task, wave and inbox responses carry a `state` record from the task state
function. The web app shows only its label and reason. No screen maps lease,
attempt outcome or readiness values to labels. The run page still shows those
values for debugging.

A wave shows its most urgent member state. The order is Blocked, Needs input,
Working, In review, Planned, Backlog, Done. Its reason counts the members, for
example "1 blocked, 2 working".

When a worker asks a question, the task shows Needs input. The task drawer
shows the question and a reply box.

## TuskerBar

TuskerBar probes the default local endpoint. It reuses a healthy daemon or
starts the bundled daemon. It does not store task state.

## Code sources

- `cmd/tusker/serve_command.go`
- `cmd/tusker/serve_actions.go`
- `cmd/tusker/serve_*.go`
- `cmd/tusker/task_state.go`
- `internal/serve/ui/src/router.tsx`
- `internal/serve/ui/src/lib/api.ts`
- `internal/serve/ui/src/lib/queries.ts`
- `apps/mac/TuskerBar/Sources/TuskerBar/RuntimeSupervisor.swift`


## Task work evidence

Task contracts and run detail lazily read a project-scoped work-evidence summary
from `GET /api/work-measurement/<task-id>?project=<registered-project-id>`.
The endpoint uses the versioned measurement collector and metrics semantics.
It requires a single task in that project, accepts only `project`, `offset` and
`limit`, and never selects historical home-directory sessions. It does not
signal operator activity, dispatch work, update acceptance, or expose a raw
filesystem download route.

Attempt pages default to 25 and are capped at 50; collection is capped at 200
attempts and 100 turns per attempt. `collectedAttempts` counts the bounded
collected set, not a claim of complete historical coverage. Collector limits,
missing usage, unavailable artifacts and ongoing attempts remain explicit.
Artifact cards and recorded checks are capped at 100; linked feedback annotations
at 50. Reaching a cap marks coverage incomplete. Metrics summarize the bounded
collected cohort before attempt pagination. Historical effective configuration
is shown only as captured by the attempt, with missing configuration identified.

The compact section connects observed metrics to source references, attempts,
existing artifact cards and checks. Attempt details load only on selection through
the existing authorized route. Source paths are display-only references. Expired
and missing artifacts have no download link. Task feedback keeps its task ID;
linked corrections retain author, time and source as annotations and never rewrite
transcripts or acceptance. Existing project/task/run events invalidate these
reads. Project/task/page keys and an identity check prevent stale navigation
responses from appearing under another task. Run recovery controls are unchanged.
