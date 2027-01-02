# Agentplane frontend

## Authored Threads

Threads are authored conversations. Sessions are execution records. With the experiment enabled the sidebar
defaults to Threads, with separate tabs for the flat Thread index and Sessions grouped by Environment. The
Sessions tab keeps its search when switching. A neutral badge on its icon counts observed running turns
across the complete Dispatcher inventory regardless of search or paging, and disappears while disconnected.
The tab and row counts use the same dimmed theme color and show `999+` above 999. Delivery errors are red.
In both tabs, clicking anywhere in a highlighted row, including its padding and status icons, opens the
Thread or Session. Inbox and row action buttons perform only their own actions.
The plus button opens an Environment picker. Threads requests the central sampler and an authored conversation;
Sessions starts with the authored option unchecked.

When enabled, a central sampler launch offers an authored Thread option checked by default. The app
pairs independent Session and Thread IDs, creates the Session once and retries only the Thread
and subscription setup. Both calls pin the Session Identity by UID. Thread Service supplies
the agent name for attribution. Every Thread server must accept UID-only creation before this
client rolls out. A tab remembers navigation IDs, never the setup script or instructions.

The sidebar and full list show open Threads by default and share the **Show closed** switch.
Row actions appear on hover or keyboard focus and stay visible on touchscreens. The row button
and the menu at the far right of the top bar offer **Close Thread**. Confirm only if at least
one attached Session is still open. Closing immediately makes the
Thread read-only for everyone, even during an active turn. The Session gets an inbox notice
and continues running. The open conversation stays visible, including revisions, with **Reopen
Thread** in place of the composer. Reopening from there, the row or the menu restores writing and
any unsent draft. The Thread watches update all views; Session archive state is independent.

The sidebar and full Thread list share a `WatchThreads` stream. Scrolling expands the window of
recent Threads. A post or edit can bring an older Thread to the top even if it wasn't loaded.
The lists sort by last activity (creation time for an empty Thread), then Thread ID, newest first.
They retain the last complete window through reconnects and expansion until `caught_up`.
Rows show the time since last activity (e.g., `11 h`), with the exact time on hover.
Both lists load older Threads on scroll.
The lists share up to four concurrent preview reads. Each preview is cached by Thread ID and
change number.
Message previews render single-line Markdown. Attached Sessions show their activity and archive markers
when their subscriptions are available. Session links follow Dispatcher subscription updates
and expire at the subscription deadline.

Every row has a fixed-width leading icon: Session status, an archive box when all known previous
Sessions are archived, or a speech bubble when there is no confirmed link. The unread dot sits
at its upper left. The upper-right pencil indicates a nonblank Thread draft outside the editor.
In both lists and the messenger header, each current Session icon shows its live inbox count at
the lower right, including queued and delivered but unacknowledged entries. Reading the Thread
does not acknowledge the Session’s inbox. Activate an inbox badge on a Thread or Session
to open that Session’s live Notifications drawer without navigating or marking the Thread read.

Unread dots in both lists compare the last message change (including edits) with a private
per-operator read position stored in the app. Only the end of the conversation visible in a focused
tab for 400 ms advances that position. Older tabs cannot move it backwards. Saving retries transient failures
up to three times for the same observed position. The Thread row and messenger show progress
and any final failure; only confirmed read positions clear unread dots. The sidebar, list and messenger share one
`WatchOperatorThreadStates` stream. A reconnect retains the last complete snapshot until the next
`caught_up`, including for an empty set.

The app stores each operator’s title and title history privately, keyed by verified OIDC issuer,
subject and Thread ID. Lists use that operator’s title.
The topbar uses the same inline editor as a Session: Enter or blur saves, Escape cancels, and blank
clears. Renaming never marks messages unread, changes list order or renames the attached Session.

The Thread list, messenger and composer use the full pane width, like Sessions.
The messenger at `/threads/:threadId` reads authored messages directly. The topbar shows
the editable title, Session status icon and Inspect Session link. Both authors’ messages and earlier revisions render
Markdown. Editing uses the original source. The composer shares the Session’s Interrupt and Send
icons. Scrolling up loads older messages automatically. Only the author
can edit a message; earlier revisions remain readable. A failed send keeps the draft and retry key
until the draft changes. Session activity and Interrupt require a matching subscription.
The app's topbar uses one page-title layout for Thread, Session, Environment and list pages:
status, parent route, title, details and a related-resource link have consistent positions and text
styles. Session and Thread links share the related-resource position. On phones, parent links remain
available and secondary details may wrap directly beneath the title; names and related links truncate to fit.
Sessions with a More menu show the Environment and harness beside the name when both fit. Otherwise
they show the Environment if it fits, then the harness if only that fits. Both remain in More.

The Thread lists, messenger and Session inspector share one attachment watch per Session. They keep
the last complete set through a reconnect until the next `caught_up`. Interrupt requires a current
attachment and an observed active turn. The messenger applies message edits and revocation at
Thread checkpoints. Its message stream resumes after the last complete checkpoint. The messenger saves the
latest 50 messages and their checkpoint together in the signed-in operator’s IndexedDB History cache.
On return it shows saved messages while catching up and waits for a live checkpoint before sending or
editing. Without a saved copy it reads the latest page. Loading earlier messages keeps the watch open.
Under the title, a line says when the Thread's subscription is waiting for notifications, declined or
stopped, or that the Thread has none; it says nothing until the subscriptions watch has caught up.

New messages use the same autosave and Drafts picker as Sessions. Drafts belong to the
signed-in operator and authored Thread. Switching attached Sessions, leaving the Thread or
reloading keeps this tab’s selection. Posting uses the selected revision as the retry key.
Posting immediately clears the editor for the next message. Success retires only the submitted
revision. Failure restores it if the editor is empty; otherwise it stays in Drafts without
replacing newer text. Editing a published message stays separate from new-message drafts.

Session rows on Home, the sidebar and Environment pages open the inspector at `/sessions/:sessionId`.
A Thread row opens the messenger. Inspect Session and Back to Thread switch between the linked views.
Back to Thread waits for the operator’s titles and shows the Thread ID only if the Thread has no saved title.
Thread URLs contain only the Thread ID. The messenger discovers attached Sessions from subscriptions,
even outside the loaded Thread list. A single Session’s status precedes the title; with multiple
Sessions, each status sits beside its Inspect Session link.
The inspector updates its link and direct input guard as attachments change. It hides input while checking
subscriptions unless the user opted in. With a current or pending Thread attachment, only checking
**Send directly to Session** reveals the input. If the initial lookup fails,
the inspector uses the link from Inspect Session or pending setup, leaving standalone input available.
This choice lasts for the current visit and is never saved.
The Session and Thread composers start at four rows.
Enter sends the message or saves an edit; Shift+Enter inserts a newline. The messenger opens at
the latest message and follows new messages until the reader scrolls up. Scrolling to the bottom
or choosing Jump to latest resumes following.
Disabling the launch option leaves these links available.

## New versions

An open tab offers a reload once the server holds a newer build; it never reloads by itself. It
checks when the tab returns to the foreground, when a lazy chunk fails to load and when it cannot
handle a stream's frame, never on a timer. A stream whose frames it cannot handle reconnects with a
delay that doubles each time up to 30 s, however many frames arrived first.
The served `index.html` names its build in a meta tag. A page without one, such as a development
server's, makes no check.

The first load leaves out the code editor. Until it arrives, code shows as plain text with hidden
characters marked, and inline code is uncoloured. If it cannot load, the text stays that way.

It also leaves out every screen but Home, and the Settings dialog: each loads the first time it
opens, under a placeholder named for it. The Settings dialog opens at once with its title, its content a placeholder
named "Settings" until its code arrives. If one cannot load, as when a tab from before a rollout asks for code the new build lacks,
its place shows the error and a Reload button, and the sidebar and other routes keep working.

The first load also leaves out the Action renderers, fetched when the first Action view opens:
until they arrive, a pending queue shows its heading without rows. If they cannot load, every
Action shows the generic view of an Action without a renderer, which offers no decision buttons on
its compact card. A pending queue then says so above its rows and offers a reload; the full card
keeps its buttons.

For reflected Actions, the recorded full RPC method selects the renderer and notification read
checks across mounts. Unknown RPCs require full review. Actions without a recorded RPC are looked up by
group and Action name, where no reflected renderer is registered, so a reflected Action's receipt from
before the method was recorded shows the generic view.

## Agent messages

Links in agent-written Markdown open in a new tab or window, leaving the Session open. Completed
Mermaid code fences render as diagrams with their source available; invalid diagrams retain their
source. Diagrams shrink to the message width and viewport height, never below 60% of natural size
(the message scrolls past that); a reduced diagram opens at full size on click. Incomplete fences remain readable while the response streams.

## Notification diagnostics

Session subscriptions show the watched Session ID and Dispatcher decision. The Dispatcher handles
them internally, so the drawer skips the external provider pickup indicator.
Subscription details show shared GitHub refresh state by category. Pull requests include separate rows for conversation comments and inline review comments, so an error or retry in one read does not hide the state of the other.

## Service responses

Action, MCP linkage, and Connection adapters use the generated protobuf readers. Unknown numeric MCP
display states remain readable as `unknown (value)`; they do not become an allowed decision or
successful state. Required identities and timestamps, decision verdicts, mutation version checks,
and nonempty watch frames remain validated.

The MCP servers page explicitly watches MCP executor groups and shows each available group's tool schema warnings. An unvalidated tool remains
callable under its usual Action policy, but its arguments are not checked against that input schema.

## Action previews

A compact Action card shows what the Action does, what it acts on, and the few arguments most
likely to change the decision, such as the query in a search. An argument belongs on it when an
operator who approved without seeing it could feel surprised or misled, or approve something they
did not mean to. Refs and commitishes, label or field selectors, filters, pagination, limits, page
sizes, and most arguments that only shape how output is presented stay in full details. The compact
card may shorten a long query, path, or title with an ellipsis instead of wrapping it. An operator can
always open full details to see omitted arguments and complete values. Omitting or shortening
these details does not remove Approve and Deny from a read that already supports inline decisions.

The CreateVolume card offers Approve and Deny when it can show the requested size, purpose, Identity,
pool, and layout. Unrecognized arguments go to full review.

An approval notification that offers Approve and Deny follows the same compact guarantee: it
shows the operation, target, and the few arguments most likely to change the decision, using
the card's omissions and shortened values. Open the request in Agentplane to see exact
arguments and complete values.

A formatted shell preview shows the interpreter and its options above the script. Arguments after
the script are counted on the compact card and can be opened separately, with their shell names
starting at `$0`. Raw retains the complete recorded call.

The expanded Actions pane and receipt details show live Gmail subjects beside recorded thread IDs
for label changes, and live Tana names beside recorded node IDs for node moves. Lookup is optional.
The view can render the saved arguments immediately and keep showing them if the lookup fails.
The page and Web Push worker both use the operator-authenticated Action Service facade.

Pending GitHub file pushes show a per-file diff in the expanded Actions card and detail view
when the old text is available. The comparison identifies the branch commit it read.
GitHub resolves the branch again when it runs the push. Files always offer their complete
proposed contents.

Calendar approvals can resolve an event or series title, schedule, scope and Google Calendar link
through the operator facade. A missing preview leaves the request's calendar and event IDs
visible. Calendar receipts use recorded results, with the complete request and response available
from Raw.
[Notification settings](actions/push/README.md) control whether a browser can show these names
in a notification.

When a request selects a named operator Identity, its approval card and receipt show the selected
Identity's UID and link to the Identity when its name resolves. The requester remains separate in the
audit details. A push for a single named request shows the selected UID and opens the card for review;
it does not offer notification decision buttons.

## Mutation progress and errors

Approve and Deny show their own request's decision in progress, and its failure beside them, on
every view of that request: the Actions pane, the attention strip, the Actions page and the details
page. Deciding several requests at once keeps each one's progress and failure on its own request.

An Environment's Suspend or Resume, Wake on message and Suspend when idle do the same per Environment. The
control holds while its change is sent, and a refusal shows in the Environment's list row, under the
Environment page's header, or under the input. What a Suspend or Resume starts shows in the Environment's
watched status. The Session view's Resume Environment is the same change: it holds while sent, on every
view of that Environment, and a refusal shows under the Session's header. Renaming the Session reports
there too; Attach and resume holds and reports beside its button.

On an Identity's page, Grant holds while sent and reports under the form. Each binding's Revoke
holds and reports in its own row, so revoking several bindings at once keeps each one's outcome.

A button that holds stops taking clicks at once but spins only from 200 ms, so a change answered sooner leaves it
looking as it was.

New Environment and Create volume hold while sent, so a second click creates nothing more, and report
a refusal beside the button. The form keeps what was entered.

The delete dialogs' Delete button, a stopped Environment's Change identity, an authored Thread's Save edit and the
OAuth consent page's Deny and Authorize hold the same way while sent. A consent decision that fails reports above
those two buttons.

Wake on message, Suspend when idle, the notification previews switch and renaming a Session or an OAuth client
mark their change with a small spinner in or beside the control, since the control itself cannot spin. It shows
from 200 ms and names the change and how long it has run on hover, tap or focus.

A change still being sent after 1 s whose control is not on screen, say an archive started in the sidebar
before it closed, spins the topbar's spinner, dimmed. Its tooltip lists each such change by operation and item,
with how long it has run, after any stream that is not current. Connection trouble keeps the spinner's colour.

## Waiting and stale content

Until a watch sends its first value, a skeleton shaped like the content stands in for it, as large as the rows,
cards or lines that replace it; a table keeps its header and search. The skeleton shows nothing for the first 200 ms,
keeping its space, names the watch on hover or tap, and from 5 s adds a caption naming the watch and how
long it has waited. Content from a watch that has been off for 5 s stays on screen, dimmed with its animations
stopped, under a "Last seen" label saying when the watch was last current (just "Last seen" when that is not known, as for a
Session's saved messages until its window catches up); tapping or hovering the label gives the
watch's state, attempt and last error. The watch's next complete value restores it: for a collection, its next
opening once caught up. Both waits are measured on the clock of the topbar's connection spinner, so they agree with
its tooltip. Controls that change what such content shows wait until its watch is current again. The System page,
the Identities list and page, every view of an Identity's bindings, the Environments list, an Environment's Status tab with
its Runtime diagnostics and retained identity record, the Volumes page and launch pickers, and the Runtime
assignments table work this way, as do the pending Actions, on their page and in the sidebar. The Session list
waits the same way for its first Sessions; an Environment group in it
whose Environment the inventory has not yet shown marks it with a skeleton dot, named for the Environments watch on hover,
tap or focus.
The Action history and an Action's details wait the same way for their reads. Reading a decided Action again keeps
its receipt on screen; a pending one waits, since its decision buttons could be out of date.
The Session view waits the same way for its first window, and keeps its history under "Last seen" while the Session
stream reconnects. An authored Thread's messenger waits the same way for its setup, its first messages and its
subscription (a skeleton dot in the title, where the Session's status goes), and keeps its messages and the
subscription's state under "Last seen" while their watches reconnect. In Settings, the OAuth clients, the MCP
servers and the registered browsers work this way too, and the notification settings, the storage usage and an OAuth
consent request wait the same way for their reads.
In the Connections table, the Identity picker and its placeholder use the same width, sized to
the input text on desktop and to the row on a phone.
Refreshing the storage usage keeps its numbers on screen while it reads them again.
A Session's notification panel, its delivery history and debug view, an Identity's egress decisions and the
identity in the new Session form wait the same way, and the notification panel keeps its last state under "Last
seen" through a reconnect. A page whose code has not arrived waits the same way, named for the page, and so does an
Action card for the Action renderers.

## References to Environments, Identities and Sessions

Wherever a page or an Action card names an Environment, an Identity or a Session, it shows that kind's icon (a box,
a fingerprint, a log) and the object's current name, found by its UID, as a link to its page. Where there is no name
to show, it shows the first 8 characters of the UID after the icon, without the kind's word; hovering shows the kind
and the whole UID. Until the watch that holds the name has caught up, a word-sized skeleton stands in for the name
and names the watch on hover, tap or focus. An Environment or Identity that the watch's complete set no longer holds
shows the name its record carries, or its short UID, dimmed, struck through and unlinked. A name never selects a
same-name replacement.

A volume has no name or page. Where one is named by UID, it reads as a phrase inside the sentence: what it holds and
the Environment it is attached to ("the workspace volume of review-box"), or its size while it is unattached ("an
unattached 1.0 GiB harness store volume"), after a database icon, unlinked. While it waits and once it is gone it
reads like the kinds above, as its short UID.

## Environment status

Hover over an Environment status icon to preview its lifecycle and readiness. Click it to keep the details open for selection and copying; click outside or press Escape to close them.

## Environment identity

The Environment Status tab shows the currently requested `spec.identity` name. Only an Environment whose
controller-reported stop stage is `Stopped` shows the identity selector and change button. Changing
or clearing it warns that the next identity can read files earlier agents left in the same
workspace. The app sends an exact namespace/name/UID target to EnvironmentService through its
authenticated facade and displays its admission refusal message. The "Retained identity record"
watches the current Environment-owned WorkloadCredential while the panel is mounted. An
empty record is not historical proof: older credentials are revoked, and the UI says this is not
a complete history. The new-environment identity picker awaits the open creation-contract question.

## Session inventory

List membership, creation order, materialization and required Environment state come from the
Dispatcher Session watch, including Sessions not yet recorded in History. The browser uses the
operator-authenticated `SessionDispatcherService.WatchSessions` Connect stream and the generated
SessionDispatcher protobuf-es messages. Each browser stream has its own upstream watch. An empty
token supplies the snapshot and `CaughtUp`; there is no ListSessions bootstrap. The browser retains
its inventory and in-memory resume token across reconnects, advancing the token only after applying
a frame. `INVALID_ARGUMENT` clears the token and starts a fresh snapshot. A page reload starts empty;
no token crosses a browser login lifetime. Disconnection retains the last view with stale health.

Titles remain App metadata. Archive state and current activity come from Dispatcher Session
observations: attached, dormant, active turn, pending commands, setup, Unknown and EnvironmentDown.
Unknown activity uses an amber question mark in the list, header and favicon. An amber dot
means a command is pending, the harness is starting or setup is in progress.
A closed admission adds a closed box to the Session mark without hiding activity; the title and favicon also
show the closure. Last-seen closure is display-only.
Running marks and active-turn controls follow those observations independently of History and
Environment inventory health. A disconnected Dispatcher watch dims and labels the last observed activity and closure; before the first observation the mark is neutral. A
reconnected watch must reach `CaughtUp` before its observations become current. Unknown and
EnvironmentDown never imply idle. History supplies conversation content and the last completed
turn's outcome. Materialization never establishes that a harness is running. A Session with no
History summary appears with its materialization state. History-only records cannot add list
members. The browser reads App metadata from its binary Connect watch. Each connection opens with
every Session, then `CaughtUp`; the last titles stay shown through a reconnect until then.
The scoped History watch supplies
summary snapshots and changes for the visible and open Sessions. Dispatcher updates reselect the
window without refetching App metadata. A replacement summary watch retains the previous view until
its snapshot is ready. Between snapshots, the browser applies changed summary fields, including
clears, while retaining unchanged metadata; it also accepts full summary updates. The sidebar watches
status fields for listed Sessions; detailed lists additionally watch last-event times, and the open
Session alone watches model activity and idle timestamps.
The sidebar keeps Search sessions and its filter menu above the scrolling list.
The chevron to the right of Search sessions expands the Show archived switch inline, above the results.

The shared [status map](ui/status_mark.ts) defines marks and colors. A running turn uses moving green
chevrons; a live harness waiting for input uses a blue dot; a last completed turn error uses a red
warning triangle (interrupts do not count); a down harness uses a gray power mark; setup, harness
attachment failure or a blocked central launch uses a red dot; and deleted or detached Sessions use a gray dot. Unknown activity
uses an amber question mark; pending work or setup uses an amber dot. Suspended Sessions use a gray
pause mark, and archived Sessions an archive mark. Environment marks use a blue play icon when ready,
a yellow clock while starting, gray pause while suspended, a red cross when failed, and a gray cross
when deleted or ended. The favicon and tab title use static equivalents from the same status table
and update on status changes.

The Session page uses Dispatcher placement to identify the exact Environment before History exists.
A detached native Session shows “Detached” separately from suspension. Its Environment
address identifies the previous host; it does not establish that a harness is running.
When the Dispatcher retains admission, messages queue until attachment. For a pinned
native continuation, select a ready Environment with the same Identity and retained storage.
The Dispatcher verifies the previous seal before queued work resumes.
Failed or unknown materialization and its reason are visible and command controls are disabled. Retained History remains visible when available. Missing identity
is reported as unknown; only an identified Environment absent from a fresh inventory is deleted.

The open Session watches the Dispatcher's bounded Session workset. Each replacement carries
its own bounds; for older servers the browser assumes 1,024 active and 20 per recent category. The conversation shows queued,
delivering, failed, and unknown commands using ordinary input bubbles and control cards. The browser
can load originals for visible receipts even before History is available. Loaded History owns
finished commands. A pending History command shows its unresolved delivery status on the same
row. The message gutter holds the progress dots, short state, and dismissal without changing the
bubble's maximum width. The dots follow
submission, Dispatcher delivery, runner admission, and the observed effect. Red identifies a
confirmed error at its boundary: a runner's refusal reads "Runner refused" and is red at runner
admission. A recorded delivery-attempt error can be red while the outcome remains unknown. Unknown outcomes without such an error leave the first unverified stage dashed.
The state opens its reason without resizing the message row. Admissions and cancellations outside
the conversation are available in Delivery history.
Through a workset watch outage, these commands stay on screen, dimmed under "Last seen" past the
topbar's grace, and the topbar's spinner names the Session commands stream. The browser reports clipped
active work or issues. When a reason is abbreviated, the browser reads the
full retained reason by command ID.

An operator can acknowledge a failed or unknown Dispatcher delivery issue. The App stores the
preference for the verified OIDC operator, Session, command ID, and exact receipt revision. Another
browser signed in as that operator sees it when it opens or returns focus to the Session. A newer
receipt revision needs separate attention. When the workset clips issues, Older delivery issues
opens the paginated receipt history, where retained failures can still be acknowledged.
The selected Session shares acknowledgement state between the conversation and Delivery history.
Opening the archive loads one page at a time, with input excerpts and requested settings from
retained receipts. Operators can open the full stored command. Dismissing a receipt updates both
views.
The browser checks saved local terminal rows against bounded Dispatcher batch reads before
hiding an equivalent acknowledged notice, including after it leaves the recent workset. Without
an exact server revision the notice remains visible. History and saved command data are unchanged.
Delivery history remains available independently of the History projection and includes previous
acknowledgements. When an exact revision has expired or was superseded, the interface reports that
loss of evidence.

History offers Dismiss for **Execution failed** on inputs and control commands, and for **No-op** on inputs.
It acknowledges the exact outcome cursor for the signed-in operator and removes the entire command
row from the conversation. **Delivery history → Dismissed outcomes** lists these
acknowledgements and their retained History evidence, including earlier dismissals. This preference
is independent of Dispatcher delivery acknowledgements and leaves the History outcome unchanged.
In the conversation gutter, both kinds of Dismiss button sit right-aligned below the dots and status.

Archive is enabled whenever the Dispatcher watch is current, whatever the Session is doing: Dispatcher
alone decides. Archive calls Dispatcher, which atomically closes admission and archives the Session,
and like Close it interrupts the turn the Session's activity shows running. Unarchive leaves the Session closed. The retained History stays
readable. An archive response does not prove that in-flight execution has stopped. Archive and
Unarchive hold only their own Session while they are sent, and a refusal shows in that Session's row
of the sidebar or the Environment page's Sessions table.

The Session list also includes the Dispatcher’s historical catalog, which preserves archive choices
for retained History IDs that have no live Session. These rows appear by default, contribute to the
archived count and filter, and can be archived or unarchived through the historical catalog API.
They open as explicitly read-only history: the App does not infer a current Environment, Identity,
harness, or Session from the record. If a live Session later appears for the same ID, its Dispatcher
row takes precedence.

## Session creation

Open **New session** from the sidebar plus, the Sessions home, or an Environment's Sessions tab.
The form is at `/#/sessions/new`. Optional `preset` and `environment` parameters prefill the SessionPreset
key and an exact Environment UID. `thread=1` prefills an authored Thread when authored Threads are enabled.
Without an explicit SessionPreset, an Environment link starts with the SessionPreset associated with that
Environment's EnvironmentPreset. The selected SessionPreset fills editable fields for the harness, model,
reasoning effort, standing instructions, and options.

For a hosted harness, select a ready Environment or a suspended Environment with wake on send. The form
shows the Environment's bound Identity, and offers working directory and setup script fields. The
`{session_id}` placeholder resolves to the new Session ID. Use **Launch a new Environment** if the target
does not exist. The Environment list's optional **Launch preset** fills editable Environment fields and
keeps that choice in `/#/environments?preset=<name>`.

For Central Sampler, the Environment is optional by default. A preset with a working directory or
setup script requires an Environment. When one is chosen, the Session uses it as the executor, shows
its bound Identity read-only, and offers the same working directory and setup fields as a hosted launch.
Without an Environment, the form offers an existing Identity and its effective policy set badges, or a
new Identity and the policy sets to grant it. A new Identity outlives the Session and is kept if Session
creation is refused. Use standing instructions to say where to work. Authored Thread creation is offered
only with Sampler and opens the Thread after the Session is accepted.

The form gives the reason beside a disabled **Create session** button. It tracks an uncertain launch by
the Session ID and, when requested, the Thread ID, including after reloading the page. Status checks do
not send another Create. Launch instructions and scripts are never stored in the browser.

Above its tabs, the Identity page shows only the Identity's description, origin and the Environments
using it. It has one tab per kind of rule its unexpired bindings bring in (Egress, Git and GitHub,
Actions, LLM routes, Sessions and Environments, Administration, Storage pools), only for kinds
present and with each tab's row count, and opens on the first. **Policy sets** and **Bindings** come
last. A rule row names each set holding it and its index there; the set's name opens that set's
rules dialog, with no hover preview. Identical rules from several sets share one row that names every source; an egress row
resolves when any source resolves it. An egress rule whose credential impersonates a Kubernetes
ServiceAccount names it (`as namespace/name`).

**Policy sets** shows known sets from unexpired bindings as
wrapping badges. A badge shows when the last binding expires and omits the countdown if any
binding is permanent. Hover or focus previews the rules and the active bindings that provide
the set. Activating a badge opens a read-only rules dialog, with links to the contributing rows
in **Bindings**. Binding rows show the same badge and dialog with their own rule diagnostics;
the binding row shows the expiry. The Identities list shows each Identity's policy set summary in a column. The Environment Identity tab shows the Identity's bindings read-only and links to the Identity view, where operators grant and revoke policies. All workloads using the Identity share its grants.
The Identities list filter can show only Identities without referring bindings. Help beside the
filter explains that it counts bindings the Identity does not own, rather than Environments,
Sessions or Connections using it.
The Identity view revokes only the Identity's own grants, those labeled with its UID; Flux-applied
bindings stay read-only.

An Environment launch suggests the first preset-derived name available for both an Environment and an Identity.
The Identity field suggests the Environment name, adding a numeric suffix if a manually entered name is
already an Identity. Choosing an existing Identity in that field creates only the Environment and leaves
that Identity and its grants unchanged, including when the launch fails. Show the same policy set summary
and the other Environments using that UID read-only. Preset grants
apply only to a new Identity. A preset that names an Identity prefills that Identity instead, and its launch
is refused while no Identity has that name; the form never creates one in its place. Launch and rebind requests
carry the chosen Identity's UID. If its name is reused before submission, the operator chooses the
replacement explicitly. Launching with a newly created Identity uses the UID PolicyService returns.

## Environment deletion and identity cleanup

Before offering deletion and again on confirmation, the app reads all Dispatcher Session
pages. It links to hosted and central Sessions using this exact Environment and blocks
deletion until all are closed. An unavailable Session inventory also blocks deletion. Until the
pages are read, a skeleton dot beside Delete names the Sessions it waits for; while the cleanup
choice waits for a watch, a dot beside it names that watch. The Identity delete dialog's Delete
likewise waits, beside a dot naming the Policy Controller, for the dry run's answer.
Recorded Sessions remain readable, but hosted Sessions lose their harness data.

The Environment list and page offer an independent identity-cleanup choice in the delete dialog when the
selected Environment names an Identity. Cleanup requires a live Identity that matches the Environment's
recorded Identity UID. The choice starts off and is unavailable for a Flux-owned Identity, an
incomplete or unhealthy Environment/Policy watch, a failed Session inventory, or an unowned PolicyBinding
still naming that Identity. Another Environment with the Identity's UID blocks cleanup, and so does a retained
Session with that UID or with the same name and no UID. These Identity checks do not prevent deleting the Environment alone. A selected cleanup waits for the Environment to disappear from the live inventory before
deleting the Identity, and shows a refusal or error with a retry action if cleanup cannot finish.

The browser's Session scan and watches are advisory. On dry run and deletion,
[PolicyService checks registered claims](../policy/SPEC.md#identity-claims) and
[blocking bindings](../policy/SPEC.md#grants). Deleting the Identity removes its owned grants.
A concurrent registration that loses to deletion fails. Launch and delivery must fail closed if
the Identity is missing. Default-on cleanup requires evidence of app-minted origin.

## Environment egress log

The log shows recent decisions attributed to the Environment's recorded Identity UID across the
Environments using it. A verified binding enables the watch even after the bound Identity is deleted.

## Langfuse trace links

`AppService.GetFrontendConfig` publishes only explicitly whitelisted browser-safe settings. An
absent setting becomes `null` in the browser and hides its link.

### Grafana and Headlamp links

When Grafana base URL, Tempo datasource UID and deployment environment are configured, Environment
and Session menus link to Grafana Explore with a TraceQL search scoped to the deployment environment.
Environment searches match the exact Environment UID, so a same-name replacement stays out;
Session searches match the public Session ID.

When Langfuse base URL, project ID, Environment namespace and ServiceAccount metadata keys are
configured, Environment and Session menus label the link **Identity LLM traces Langfuse** and search
the project's last 24 hours by the Environment's bound Identity name and UID. Native Session and
Environment links may include other Sessions and older same-name Environment instances. Central
Session links instead filter by public Session ID through the configured `session_metadata_key`.
That attribution depends on a trusted sampler, LLM ingress and LiteLLM metadata promotion. An
Environment trace link is hidden when its descriptor lacks either Identity field.

When a Headlamp base URL and cluster name are configured, the Environment page links its Kubernetes
objects to Headlamp; opening them requires the operator's Headlamp login.

### Session options

The launch form's collapsed **Session options** disclosure summarizes options away from their defaults,
or `none set`. Launch starts from the SessionPreset and may replace its options. On the live Session
page, **More → Session options** opens the editor. Both editors accept the typed message as protobuf
JSON and show errors beside the editor. The live editor saves only the changed paths through the
App's plain Dispatcher proxy and disables editing until the Session watch is current.

## Session names

An operator can set, rename, or clear a Session name from the Session view. An unnamed Session displays
its ID as a placeholder; clearing the name restores that placeholder.

The Session header and **More** menu show the Environment name from inventory for the Dispatcher's
placement UID, including a central sampler's executor UID when present. Without that inventory row
they show the short UID. A central sampler Session with no placement UID appears under **No
Environment**. Its composer does not depend on the Environment watch; input still goes to Dispatcher
by Session ID. Session search and the notification drawer resolve Environment names from inventory.
A Session never links to a same-name replacement of its Environment. **More** also links to the
Identity recorded on the Session, by UID, even when there is no Environment.

An Environment's Sessions tab combines exact-UID live placement with the Sessions History reports
for that UID. Load more pages History on demand. Dispatcher and Environment watches still supply
live status; returning to the Environment page refreshes its History membership.

## Session command outcomes

On the Session page, **More → Executor Environments** opens a dialog when History has recorded
Sampler executor intents. It lists the exact target UIDs, including those absent from the
Environment watch. A listed target records intent, not a successful execution. Status comes from the
Environment watch and is marked last seen when the watch is stale.

The Session shows command failures, refusals, unconfirmed Dispatcher receipts and unknown delivery
outcomes below the command, including the reason when available. For an attempted command without
a receipt, reload, reconnect and Retry first read its Dispatch by ID. The full command and Session must
match the saved record. A missing live Dispatch allows the browser to retry a Session-addressed command
with its original ID and payload. An incomplete or contradictory receipt, or a lookup error, leaves
the command unconfirmed. Older commands with uncertain or Environment-addressed destinations offer
Check status and retain their original input.

A failed model turn keeps partial output and shows its terminal diagnostic at the completion
position. It does not unconfirm input or create a delivery retry. A later input can still go to an
eligible dormant Session, which Dispatcher wakes as needed. After interruption or harness loss,
streamed text, tool arguments and any harness-reported tool output remain visible; items without
terminal native results stay incomplete. Unfinished tool results remain unknown and are not retried
automatically. A resumed native session can revise continuation content. The view
marks revised or unknown continuation state separately from execution outcomes; retained content
and successful tools carry no badge. Missing content is labeled **not retained in model context**
and stays expandable. Revised tool content is labeled **Continuation output**. An interrupted item
does not become streaming again when a later turn starts.

## Composer drafts

The composer watches changes to this operator's drafts for its attachment. Sidebar pencils
watch Session draft changes across the account. Each watch triggers a fresh read on connection
and after changes. Pending local writes retry even without a server notification.

- Drafts are private to the signed-in operator and Session. The picker lists saved drafts; each tab
  chooses its own editor and keeps the selected text when switching Sessions. Sync updates the list,
  never the text in an open editor. Tabs that have verified the same account share pending edits
  for the Session through the picker even while server sync is unavailable.
  Returning to a Session already verified for this operator in this tab restores its selected draft
  immediately, even while the next server read is pending. The picker stays open when History finishes loading.
  The button counts nonblank drafts this tab can switch to, excluding the revision in the editor.
  A pencil in the upper corner of a Session mark means it has an unsent nonblank draft; the
  open Session excludes the draft currently visible in its composer, just like the button.
- Draft editing does not require fresh History, a running Environment, or permission to send. Local
  edits retry sync on reconnect. The browser saves each change locally and can sync several edits
  together. A stale tab that edits a changed or discarded revision gets a separate draft, including
  when the tab selected that revision midway through a burst of typing.
- A dot on the Drafts button marks pending changes or save problems. The button tooltip, accessible
  label, and menu explain the status without moving the composer. The dot and draft count scale with
  the composer text. The dot clears when the App confirms the last pending change and there are no
  save problems.
- Emptying the editor discards its revision and offers Undo. Send clears the editor once the browser
  saves the command. The picker keeps that draft until Dispatcher confirms the same Session, command
  ID and original input text. A reload checks saved drafts again. Only the sent revision retires.
  Dispatcher owns delivery.

The new Session form and the composer group model choices by the catalog’s route groups.
Show only routes offered by the selected harness and omit empty groups. The closed picker
includes the group name. Group order never changes the default route or the active Session’s
model or reasoning effort. A catalog without groups gives a flat picker.

On phones, the composer has one toolbar below the textbox. The current model and reasoning
effort share a button that opens a dialog with both selectors. A Drafts icon, Send, and Interrupt stay
in that toolbar; Resume Environment replaces the two send controls when needed.

## Composer activity

The composer shows the age of the Session's latest model-originated activity beside Send on wide
screens and at the history tail on phones. The folded summary derives it from assistant/reasoning
output and generated tool calls/arguments, excluding tool output, user input, harness bookkeeping and
turn completion. It is a proxy for model-request recency, not a provider request time or cache hit;
without a qualifying event the age is unknown. Model activity and turn completion remain separate
signals; when Dispatcher confirms idle and their ages match within a minute, the composer combines
them while keeping the exact idle timestamp on hover.

The next idle-suspension deadline comes from the current Environment snapshot and counts down on the
browser clock. Stale inventory makes it unavailable; an Environment not yet observed has no deadline.
Runner busy reasons take precedence. Details link to every responsible Session, including siblings
outside the current list; when a sibling keeps the Environment busy, the hint links to it. Busy
reasons include active turns, pending commands, setup, activation and
command admission; terminals and background processes do not count. During startup, the hint says
the Environment is starting and the countdown waits for readiness. Countdown ticks send no requests.

History sync failures appear in the conversation with the error and automatic retry status. Saved
messages remain visible while synchronization recovers. The warning clears when the failed sync
requests succeed.

## Command delivery updates

The browser saves pending commands, input echoes and Dispatcher watch cursors in a dedicated
IndexedDB database outside the evictable History cache. Command, admission and Dispatch fields
are binary protobuf. Sending waits for the command and its attempt marker to commit. Tabs
re-read the Session's records on notification. Receipt ownership and echo handoff are transactional.
Older localStorage command records are ignored.

While commands are queued or delivering, the browser watches every pending Dispatch in batches
of up to 1,000 IDs for compatibility with older Dispatchers. A smaller limit reported by any
replica repartitions the watch. Each batch resumes only from its own exact filter's checkpoint.
The watch is current once every batch applies and saves its `CaughtUp` checkpoint. Until then, and through a
disconnect, the Session's pending commands dim under "Last seen" past the topbar's grace, and the
topbar's spinner names the Command delivery stream with its attempt and last error; the grace
also covers the clean closure of an expected watch lease renewal. The label gives no time until
the watch has applied a checkpoint, as the states shown until then were stored earlier. Each
connection has one minute to reach its first checkpoint before the browser reports a timeout and
retries. Nothing is marked once no command is left to watch. Previously saved receipts remain
visible, and History continues to supply command outcomes.

## Environment resources

The browser watches summaries in batches and opens a detail watch for the visible Status tab.

The Environment status icon in the sidebar, Environment list, and Environment header has a fixed-width slot so warnings do not shift names.
Its lower-right corner shows a red memory stick for low memory and a red disk for low space or inodes when the Environments service reports resource pressure.
Corner badges use a page-colored outline that follows the shape of the icon, unread dot, or notification digits.
Notification counts are colored digits with no background.
Hover or open the icon for the lifecycle headline, a brief readiness explanation, and at most two active resource warnings (critical first). A ready Environment without warnings shows only workspace disk usage when available. Warning rows mark affected resources with red icons. Pin the preview to reveal the Open Status link for the full conditions, containers, and readings. Memory, disk space, and inodes all show the percentage used.
The Environment list also spells out the warnings beside status. The Status tab shows
per-container RAM and backing filesystem bytes and inodes with sample age. An absent or
expired sample has no gauge or warning. Without a container memory limit the row shows usage
without a percentage. Launcher and backing filesystem readings do not describe free guest
RAM or filesystem space inside a guest disk.

## Runtime diagnostics

The active Status tab watches Runtime diagnostics through the authenticated app.
It stops observing when the tab closes or the Environment is suspended. During reconnect it
labels the most recent observation for the same workload as last seen. It requires matching namespace/name/UID, a workload incarnation, an observation timestamp and
a Runtime boot ID before displaying a snapshot. Missing or mismatched evidence is unavailable.

The Status tab shows the Runtime's desired lifecycle mode and generation alongside the aggregate
controller's published stage. When progress belongs to the desired generation, it also shows the
controller's first unmet barrier and its resource/process identity, available admission count,
journal seal identity, acknowledgement cursor, and surfaced lifecycle error. When progress belongs
to an older generation, it is labeled as last progress and its blocker and error are withheld.

The browser uses binary Connect to watch, create and delete retained volumes. Mutations never
retry over JSON. Both launch pickers share a watch. An unavailable selection stays visible
and blocks launch until it becomes available again or the operator changes it. During reconnect,
the last choices stay visible but cannot be selected.

Choose whether a new Environment **Runs on** a Pod or a VM. A Pod needs CPU and memory requests
and limits, which a preset fills in; EnvironmentService checks the quantities. A VM has one fixed size.
**Pod resources** and **Volumes** start collapsed. Collapsed, each shows a one-line summary of
its values, or names what a launch still needs (an empty CPU or memory field, a pool, a capacity,
a volume to reuse) in red.

A launch always attaches a workspace and a harness store. For each, choose **Create new**
in a storage pool or **Use existing**, which offers only volumes whose layout the Pod or VM can mount. Both start on **Create new**;
a preset can fill the pool and capacity. A missing pool blocks that allocation;
choose another pool or reuse an available volume. Whole GiB amounts appear in GiB;
other capacities appear in bytes. Edits and retries preserve exact bytes.
The selected option is what the launch does. **Use existing** blocks launch until a volume is picked;
each option keeps its input while the other is selected.

**New Environment** allocates fresh slots in order, then launches with the resulting
and reused IDs. A failure shows each requested ID and whether creation was
confirmed. In the same form **Retry launch** keeps the original settings and
IDs, skips confirmed allocations and repeats any unconfirmed request exactly.
**Edit launch** starts a new attempt. Allocated volumes remain in the inventory
for reuse or deletion, including after leaving the page.

The manual create form lists storage pools by name and submits the selected UID.
It disables creation when no pools are configured. The inventory gets the
StorageClass from the Kubernetes backing, including for unassigned Volumes.

The Volumes page (/volumes) lists storage pools with their backend, storage
class, requested capacity and ceiling. A missing ceiling means unlimited, shown as ∞;
zero blocks allocations. Expand a pool for its UID and exact byte counts.
The snapshot refreshes when watched pool membership changes or the operator
clicks **Refresh pools**. While it refreshes, the last completed table stays visible with its details
expanded; updated totals replace the old values in the same rows. A failed read removes the totals. Volume rows match
the current pool by UID, with the full UID in the volume details. A pool UID
missing from the snapshot reads as unknown. Search includes pool
names and UIDs. Volume management works independently of the pool read.

The page watches all retained volumes,
including attached and deleting ones, with links to the attached Environments and to the Sessions
that keep each harness store. Agentplane's columns (purpose, capacity, attachment, Sessions, pool,
layout) come before the Kubernetes claim state and storage class. On a phone they fold under the
volume's ID. Tapping or clicking a row anywhere outside its links and controls expands it: its
Agentplane IDs, then its Kubernetes claim. Expanded volumes and pools give labels only the space
they need; long IDs and claim names use the remaining width and wrap there.
An unattached volume whose claim a launch cannot mount
reads **Not attached** with a warning mark that says why on hover, focus or tap.

Only the inventory offers deletion. Every row has a delete button. An unattached volume with a
pinned pending, bound, lost or missing claim can be deleted after confirming its full ID and storage
details, unless it is a harness store that an open Session keeps and whose claim is not missing.
Closed and archived Sessions do not hold their store: deleting it means they can never reopen.
Otherwise the button is disabled, and hovering, focusing or tapping it says why. The service rechecks attachment and claim
ownership. The watch updates and removes individual rows, preserving search and expanded details.
While reconnecting, the last complete inventory remains visible and deletion is disabled until
the replacement snapshot is complete. The page offers an explicit retry for unfinished deletions,
including claims still terminating. It never retries a deletion automatically.

**Delete unused** offers the deletable workspaces and harness stores matching the current search,
across the whole inventory when the search is empty. It skips deletions already in progress. Its
dialog asks which groups to delete: volumes whose claim is missing, unattached workspaces, harness
stores no Session uses, and harness stores of closed Sessions. All but the last start chosen. The
confirmation lists the exact volumes and total capacity. A volume that becomes ineligible disables
an open confirmation.
Each deletion is checked independently. Failures identify the affected volumes.

The Environments list includes a Runtime assignments table from the EnvironmentService's watched
inventory. It shows each Environment's Runtime generation, incarnation, host and port, expected peer
URI, admission mode, and accepted boot ID. Selecting an Environment opens its Environment page. Each complete snapshot
replaces the table. During reconnect the last seen rows stay visible with navigation disabled.

## Page titles

System and Connection enrollment use the same level-one heading in the shell bar as the other routed pages,
at desktop and phone widths. The enrollment form does not repeat that heading. After a decision, its heading
changes to the result, with the next step in the body.

## System status

The System page refreshes App component health every 15 seconds and watches health checks and journal
samples independently. It lists every
component's health check first. Each service with a journal then gets
its own section, headed by its name and status, holding that service's tables. History's and
Sampler's sections each show the service's journal storage (Session count, PostgreSQL's estimate of
its blocks and the block table's size on disk), its Goose schema version, why
background migrations pause, and each background migration's state, rows updated and cursor. The
Action Service and Session Dispatcher sections also show migrations, without journal storage.
System shows “Unknown to this replica” alongside the reported state when the responding replica
can see a migration but has no batch registered for it. Another replica may be running it.
The migration data comes from that service's own `MigrationService.WatchMigrations` through the App's
operator-only plain proxy.
Health checks, journal storage and migrations each wait and go stale as § Waiting and stale content says.

## Resource details sections

Identity detail and Environment status use compact, consistent spacing between sections and between each
section heading and its content. A section heading is one level below the page title; a subsection title
is one level below its containing section. The same heading order applies at phone and desktop widths.

## Policy binding status

A reader's refusal applies only to the binding generation it observed. A condition for another
generation keeps the binding "Not yet judged" until readers catch up. A current refusal or a
missing or recreated selected PolicySet still shows "Refused". Binding views follow each ordered
PolicySet reference by its UID, the only part PolicyService keeps, and label it with that set's name.
A same-named replacement does not inherit a binding. A reference to a missing set shows its UID and
contributes no effective sets or rules.

The Policies table displays the conditions delivered by the PolicyService binding watch. When a Binding name
and its Revoke button do not fit beside each other, the name gets the full line and Revoke moves below it.
The status stays beside the name and binding details use the full row at either width.
The Identity page's **Actions** tab and the Environment **Identity** tab show the Action
Service's effective auto-approval rules by Action group. Rules for the same Actions and execution profile
share a row, their conditions joined by "or"; a rule that takes any arguments covers the others. A row
names its set and rule indices, shows a set execution profile, and folds a long Action list to its first
names and a count. How the rules match, including that a rule without a profile matches only
unprofiled requests, sits behind an info icon. Both tabs watch an exact Identity
UID. A missing or replaced binding never selects a successor's policy. An Environment without
a verified Identity opens neither policy watch. A disconnected watch labels the
last complete result until a new frame arrives.
Egress catalog details come from PolicyService diagnostics.
Each PolicySet name previews up to two of its rules on hover or keyboard focus. Activating a name
opens that set's full details inline; activating it again or pressing Escape closes the details.
Only one PolicySet opens at a time, and egress labels apply only to diagnostics matching the
watched PolicySet UID and generation.

Expanded PolicySet details group configured rules by kind, one short row per rule, and omit
default scope (any path, no credential, private addresses refused). A **Raw** switch shows the
set's full JSON. A configured rule does not establish effective access; bindings and runtime
policy determine which rules apply. Compact previews mark omitted scope and retain the
caller-supplied egress diagnostic for the matching PolicySet version. An egress rule names its
credential; the credential's description and presentation targets show on hover, never its value.

## Tool calls

A lone tool call renders its compact tool summary directly. Only runs of multiple steps have an
additional group summary. Expanding a tool call reserves room for its arguments and output before
the next history row. Marked multipart tool results show text and inline PNG previews in order.
Legacy output remains literal, even when it resembles a multipart result.

## Session history scrolling

A Session's conversation can grow long, include messages of different heights, and change while
someone is reading it. The following are promises to the reader; they do not prescribe how the
browser loads, stores, or draws the conversation. These guarantees cover the supported Chromium
browser on desktop and phone.

### Guarantees

- **Opening a Session for the first time** scrolls to the Session's tail;
  the most recent message is what the reader sees first.
- **Recent history is immediately readable** — opening a Session shows enough preceding conversation
  to scroll naturally without a page-by-page wait. A short Session shows its full history.
- **Older history arrives before it is needed** — scrolling toward the start of the visible history
  reveals earlier messages without stopping at an empty edge. While earlier messages exist, the space above the
  oldest one shown is kept for them; while they load, a skeleton there names "Earlier messages", as any wait does.
- **Returning to a retained Session** shows its saved messages immediately. Until the window catches
  up they are last seen: past the topbar's grace they dim under “Last seen”, as content from any
  stream still connecting does, with no time on the label, since the window has not confirmed them.
  Returning to a retained reading position keeps the reader on that message. When following the
  bottom, a gap of over 300 raw events prompts a read of the newest page. If the page is separated
  from the cached messages, it replaces them once ready unless the reader scrolled up meanwhile.
  Otherwise the view follows on incrementally. “Jump to where I left off” shows the previous
  visit’s last message with a “New since your last visit” divider. Scrolling down loads newer
  messages a page at a time without moving the reader. When the pages meet, reading continues
  into live history. “Jump to latest” skips directly to the live end even during a page read.
- **Reloading or opening a second tab in the same login** resumes a saved window once History has
  listed the Session's newest turns. The browser stores a window's History Events, the cuts its
  budgets made in their bodies, where it starts and the cursor it reaches in one IndexedDB record,
  folds them into rows and follows on from that cursor. A body a budget cut is read whole when a
  view shows it whole. Up to seven older ranges share the record and its storage accounting.
  Coverage excludes context entries. Paging back from the latest range joins ranges when the
  intervening messages have been read.
- **Local storage is disposable.** Saved history is plain IndexedDB data, scoped to the operator's
  account and Session. Opening a Session requires History's turn listing. Explicit sign-out removes
  the profile’s Session history bucket, including copies held on disk by other tabs. Browsers without
  named storage buckets keep history in memory. Storage pressure sheds the least recently opened
  Sessions. Settings → Storage reports saved bytes and Sessions, and the browser’s estimate of
  whole-site usage and quota. Refresh takes a new snapshot.
  Unavailable storage falls back to live reads; drafts and pending input are outside this cache.
- **An appended message, reader at the bottom**: the view follows it into view. "At the bottom"
  tolerates a small amount of slack — a reader a few pixels off the exact bottom (scroll momentum,
  subpixel rounding) still counts as following.
- **An appended message, reader scrolled up**: nothing moves. The reader keeps reading exactly
  where they were.
- **A message actively streaming, reader following, it is the last message**: the view tracks its
  growth so the growing edge stays visible. When the message is taller than the viewport, its
  growing tail takes priority over keeping its start visible.
- **A message actively streaming or otherwise resizing anywhere else** — off-screen above or below
  the viewport, or while the reader is not following — must not move the reader's scroll position,
  even by a pixel.
- **Opening or closing a row** — a run, a tool call, an output past its height cap — keeps the row
  the reader clicked in place, growing or shrinking below it, while messages arrive or the reader
  follows the bottom. The click disengages following until the reader returns to the bottom,
  unless the whole Session fits the view and has nothing to scroll away from.
- **A deliberate scroll** (wheel, drag, keyboard, touch) away from the bottom disengages following
  immediately, without lag or fighting the input.
- **Returning to the bottom** re-engages following, with the same tolerance as above.
- **A running Session whose end is off screen** — the reader scrolled up, or opened a row that grew past
  the view — shows a "Jump to latest" control; one click returns to the end and resumes following.
- **Scrolling into older messages** keeps the row the reader was viewing in the same place as
  earlier content appears — no blank flash or temporary jump, even in a short Session.
- **A window/viewport resize** (browser resize, mobile address-bar collapse, orientation change, an
  on-screen keyboard opening): following stays pinned to the bottom through the resize; not
  following keeps the reader's current row in place and shifts only off-screen content.
- **Text selection, copy, and find-in-page** work across the entire Session, not just the
  portion currently on screen.
- None of the above ever produces a visible flash of blank space or a scrollbar that visibly jumps
  and then corrects.

## Session view recorder

Session view recorder can record scrolling across Session switches and download the recording locally.
The recording includes Session/view identities, bounded row geometry and virtualizer state, and
before/after geometry for component scroll corrections. It excludes message bodies and tool
payloads. Layout sampling runs only while recording; the export reports truncation when its
snapshot limit is reached.
