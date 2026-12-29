"""Python fixture setup for the Agentplane browser harness.

Tests compose setup (flags and scene builders on `window.agentplaneVisual`) and choose
the route before mounting React; subsequent interactions use ordinary Playwright locators.
"""

from enum import StrEnum
from typing import Literal, NotRequired, TypedDict

from playwright.async_api import Page, expect

from agentplane.proto import event_pb2

# gazelle:include_dep @pypi//protobuf

IDLE_SESSION = "5f1c4a2e-0000-4000-8000-000000000001"
RUNNING_SESSION = "5f1c4a2e-0000-4000-8000-000000000002"
UNNAMED_SESSION = "5f1c4a2e-0000-4000-8000-000000000000"
SUSPENDED_SESSION = "5f1c4a2e-0000-4000-8000-000000000004"
DELETED_ENVIRONMENT_SESSION = "5f1c4a2e-0000-4000-8000-000000000005"
CODEX_ACTIVITY_HISTORY_IDLE_SESSION = "5f1c4a2e-0000-4000-8000-000000000010"
CODEX_ACTIVITY_HISTORY_RUNNING_SESSION = "5f1c4a2e-0000-4000-8000-000000000011"
CODEX_ACTIVITY_RESTARTING_SESSION = "5f1c4a2e-0000-4000-8000-000000000012"
# The harness's Connection still bound to a ServiceAccount (`sampleConnection()`).
BOUND_CONNECTION = "10000000-0000-4000-8000-000000000001"


class Flag(StrEnum):
    """A switch on the harness's mock services; the value is its name in visual_entry.tsx's `Flag`."""

    ROUTE_GROUPS = "routeGroups"
    AUTHORED_THREADS = "authoredThreads"
    CLOSED_SESSION = "closedSession"
    MANY_SESSIONS = "manySessions"
    READ_POSITION_OUTAGE = "readPositionOutage"
    READ_POSITION_DENIED = "readPositionDenied"
    CENTRAL_SAMPLER_ENABLED = "centralSamplerEnabled"
    CLAUDE_PAUSED = "claudePaused"
    WATCH_STALE = "watchStale"
    SESSION_DATABASE_DISCONNECTED = "sessionDatabaseDisconnected"
    SESSION_STREAM_DROPPED = "sessionStreamDropped"
    INVENTORY_STREAM_DROPPED = "inventoryStreamDropped"
    SESSION_HISTORY_SYNC_RECONNECTING = "sessionHistorySyncReconnecting"
    SESSION_WINDOW_WAITING = "sessionWindowWaiting"
    SESSION_CATCHING_UP = "sessionCatchingUp"
    SESSION_SAVED_CATCHING_UP = "sessionSavedCatchingUp"
    SESSION_HISTORY_SYNC_UNAVAILABLE = "sessionHistorySyncUnavailable"
    COMMAND_ADMISSION_TIMED_OUT = "commandAdmissionTimedOut"
    COMMAND_SUBMISSION_REFUSED = "commandSubmissionRefused"
    DISPATCH_WATCH_UNAVAILABLE = "dispatchWatchUnavailable"
    PENDING_ACTIONS = "pendingActions"
    PROFILED_ACTION = "profiledAction"
    # Two opted-in reads ahead of PENDING_ACTIONS: a queue that overflows the attention strip even
    # after one decision.
    PENDING_ACTION_OVERFLOW = "pendingActionOverflow"
    COMPACT_POD_ACTION = "compactPodAction"
    GMAIL_DRAFT_HISTORY = "gmailDraftHistory"
    PAGED_ACTION_HISTORY = "pagedActionHistory"
    ACTION_GROUPS_UNAVAILABLE = "actionGroupsUnavailable"
    NOTIFICATION_STATUS_UNAVAILABLE = "notificationStatusUnavailable"
    NOTIFICATION_STREAM_DROPPED = "notificationStreamDropped"
    NOTIFICATION_EXTRA_ENTRY = "notificationExtraEntry"
    PUSH_BROWSER_ADDED = "pushBrowserAdded"
    CONNECTION_RENAMED = "connectionRenamed"
    UNKNOWN_MCP_STATUS = "unknownMcpStatus"
    MCP_LINKAGE_CHANGED = "mcpLinkageChanged"
    MCP_HEALTH_CHANGED = "mcpHealthChanged"
    IDENTITY_WATCH_UNAVAILABLE = "identityWatchUnavailable"
    IDENTITY_BINDINGS_UNAVAILABLE = "identityBindingsUnavailable"
    # The identity watch sends its opening, then drops; every reconnect fails.
    IDENTITY_STREAM_DROPPED = "identityStreamDropped"
    # The volume watch sends its opening, then drops; every reconnect fails.
    VOLUME_STREAM_DROPPED = "volumeStreamDropped"
    # The health checks watch opens and sends nothing.
    HEALTH_CHECKS_WAITING = "healthChecksWaiting"
    # The Session metadata watch opens and sends nothing.
    SESSIONS_WAITING = "sessionsWaiting"
    # The Environments inventory watch opens and sends nothing.
    INVENTORY_WAITING = "inventoryWaiting"
    # The pending Action watch opens and sends nothing.
    ACTIONS_WAITING = "actionsWaiting"


class Scene(StrEnum):
    """A fixture builder taking no arguments; the value is its name on `window.agentplaneVisual`."""

    ADD_PROVISIONING_ENVIRONMENT = "addProvisioningEnvironment"
    ADD_SUSPENDED_ENVIRONMENTS = "addSuspendedEnvironments"
    LONG_PENDING_ACTION = "longPendingAction"
    HIDDEN_CODEPOINTS = "hiddenCodepoints"
    DORMANT_SESSION = "dormantSession"
    DISPATCHER_ACTIVITY_HOST = "dispatcherActivityHost"
    INTERLEAVED_EVENTS = "interleavedEvents"
    SHORT_SESSION_SWITCH_HISTORY = "shortSessionSwitchHistory"
    LIFECYCLE_GROUP = "lifecycleGroup"
    SESSION_SETUP = "sessionSetup"
    SESSION_SETUP_RUNNING = "sessionSetupRunning"
    AUTOSUSPEND_COUNTDOWN = "autosuspendCountdown"
    AUTOSUSPEND_BUSY = "autosuspendBusy"
    AUTOSUSPEND_STARTING = "autosuspendStarting"
    SHELL_CALLS = "shellCalls"
    WRAPPED_OUTPUT_HISTORY = "wrappedOutputHistory"
    COLLAPSIBLE_COMMAND_HISTORY = "collapsibleCommandHistory"
    MID_SESSION_COMMAND_HISTORY = "midSessionCommandHistory"
    STREAMING_INTERLEAVED = "streamingInterleaved"
    LONG_STANDALONE_REASONING = "longStandaloneReasoning"
    UNFINISHED_REASONING = "unfinishedReasoning"
    COMMAND_PROGRESS = "commandProgress"
    PENDING_COMMANDS = "pendingCommands"
    PENDING_INPUT_ECHO = "pendingInputEcho"
    COMMAND_OUTCOMES = "commandOutcomes"
    DISPATCH_WORKSET = "dispatchWorkset"
    OUTSTANDING_COMMAND_CONVERSATION = "outstandingCommandConversation"
    VERSIONED_DISPATCH_WORKSET = "versionedDispatchWorkset"
    SAVED_DELIVERY_ISSUE_OUTSIDE_WORKSET = "savedDeliveryIssueOutsideWorkset"
    REMEMBER_PENDING_INPUT = "rememberPendingInput"
    REMEMBER_INPUT_ECHO = "rememberInputEcho"
    REMEMBER_SETTLED_COMMANDS = "rememberSettledCommands"
    COMPLETED_ROLLOUT = "completedRollout"
    REPORTED_ROLLOUT = "reportedRollout"


class ToolCall(TypedDict):
    tool: str
    arguments: dict[str, str]
    output: NotRequired[str]


class LiveSession:
    """`RUNNING_SESSION`, mid-turn, extended one protocol event per call as History folds it.

    Each call returns the event's cursor; the history's projection cursor reaches it once the app
    has applied the event.
    """

    def __init__(self, page: Page) -> None:
        self.page = page

    async def _append(self, method: str, *arguments: object) -> int:
        return int(
            await self.page.evaluate(
                "([method, args]) => window.agentplaneVisual.live()[method](...args)", [method, list(arguments)]
            )
        )

    async def item_started(self, item_id: str, kind: event_pb2.ItemKind, tool_name: str = "") -> int:
        return await self._append("itemStarted", item_id, kind, tool_name)

    async def text_delta(self, item_id: str, text: str) -> int:
        return await self._append("textDelta", item_id, text)

    async def text_completed(self, item_id: str, text: str) -> int:
        return await self._append("textCompleted", item_id, text)

    async def tool_arguments(self, item_id: str, arguments_json: str) -> int:
        return await self._append("toolArguments", item_id, arguments_json)

    async def tool_output_delta(self, item_id: str, text: str) -> int:
        return await self._append("toolOutputDelta", item_id, text)

    async def tool_completed(self, item_id: str, output: str, *, succeeded: bool) -> int:
        return await self._append("toolCompleted", item_id, output, succeeded)

    async def message(self, item_id: str, text: str) -> int:
        """A finished assistant message: started, then completed with `text`."""
        await self.item_started(item_id, event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        return await self.text_completed(item_id, text)


class AgentplaneFixture:
    def __init__(self, page: Page) -> None:
        self.page = page

    async def live_session(self) -> LiveSession:
        """Serve `RUNNING_SESSION` as an empty running turn that the returned handle extends."""
        await self.page.evaluate("() => window.agentplaneVisual.liveSession()")
        return LiveSession(self.page)

    async def paged_history(self, earlier: list[str], latest: list[str]) -> None:
        """Give the production window two turns of stored messages."""
        await self.page.evaluate(
            "([earlier, latest]) => window.agentplaneVisual.pagedHistory(earlier, latest)", [earlier, latest]
        )

    async def hold_earlier_history(self, held: bool) -> None:
        await self.page.evaluate("held => window.agentplaneVisual.holdEarlierHistory(held)", held)

    async def add_session(self, session: dict[str, object]) -> None:
        await self.page.evaluate("session => window.agentplaneVisual.addSession(session)", session)

    async def set_dispatcher_activity(self, session_id: str, activity: dict[str, object]) -> None:
        await self.page.evaluate(
            "([sessionId, activity]) => window.agentplaneVisual.setDispatcherActivity(sessionId, activity)",
            [session_id, activity],
        )

    async def seed_read_thread(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.seedReadThread()")

    async def other_thread_reply(self, body: str) -> None:
        await self.page.evaluate("body => window.agentplaneVisual.otherThreadReply(body)", body)

    async def hold_posts(self, hold: bool) -> None:
        await self.page.evaluate("hold => window.agentplaneVisual.holdPosts(hold)", hold)

    async def post_keys(self) -> list[str]:
        keys: object = await self.page.evaluate("window.agentplaneVisual.postKeys")
        assert isinstance(keys, list)
        assert all(isinstance(key, str) for key in keys)
        return keys

    async def mount_app(self, route: str) -> None:
        await self.page.evaluate("route => window.agentplaneVisual.mountApp(route)", route)
        await expect(self.page.locator("#app > *").first).to_be_attached()

    async def serve_new_build(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.serveNewBuild()")

    async def as_vm_environment(self, name: str) -> None:
        await self.page.evaluate("name => window.agentplaneVisual.asVmEnvironment(name)", name)

    async def set_running_environment_conditions(self, name: str) -> None:
        await self.page.evaluate("name => window.agentplaneVisual.setRunningEnvironmentConditions(name)", name)

    async def add_realistic_policy_grants(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.addRealisticPolicyGrants()")

    async def set_environment_preset(self, environment: str, preset: str) -> None:
        await self.page.evaluate(
            "([environment, preset]) => window.agentplaneVisual.setEnvironmentPreset(environment, preset)",
            [environment, preset],
        )

    async def bind_environment_identity(self, environment: str, identity: str) -> None:
        await self.page.evaluate(
            "([environment, identity]) => window.agentplaneVisual.bindEnvironmentIdentity(environment, identity)",
            [environment, identity],
        )

    async def set_session_archived(self, session_id: str, archived: bool) -> None:
        await self.page.evaluate(
            "([sessionId, archived]) => window.agentplaneVisual.setSessionArchived(sessionId, archived)",
            [session_id, archived],
        )

    async def set_historical_session(self, session_id: str, archived: bool) -> None:
        await self.page.evaluate(
            "([sessionId, archived]) => window.agentplaneVisual.setHistoricalSession(sessionId, archived)",
            [session_id, archived],
        )

    async def set_required_environment(self, session_id: str, deleted: bool) -> None:
        await self.page.evaluate(
            "([sessionId, deleted]) => window.agentplaneVisual.setRequiredEnvironment(sessionId, deleted)",
            [session_id, deleted],
        )

    async def set_retained_mailbox(self, session_id: str, state: str, reason: str | None) -> None:
        await self.page.evaluate(
            "([sessionId, state, reason]) => window.agentplaneVisual.setRetainedMailbox(sessionId, state, reason)",
            [session_id, state, reason],
        )

    async def mount_notification_status(self, session_id: str, *, deleted: bool) -> None:
        await self.page.evaluate(
            "([sessionId, deleted]) => window.agentplaneVisual.mountNotificationStatus(sessionId, deleted)",
            [session_id, deleted],
        )

    async def name_session(self, session_id: str, name: str) -> None:
        await self.page.evaluate("([id, name]) => window.agentplaneVisual.nameSession(id, name)", [session_id, name])

    async def central_sampler_on_environment(self, session_id: str, environment: str) -> None:
        await self.page.evaluate(
            "([id, environment]) => window.agentplaneVisual.centralSamplerOnEnvironment(id, environment)",
            [session_id, environment],
        )

    async def mount_session(self, session_id: str) -> None:
        await self.mount_app(f"/sessions/{session_id}")

    async def mount_environment_identity(self, name: str | None, *, width: int) -> None:
        await self.page.evaluate(
            "([name, width]) => window.agentplaneVisual.mountEnvironmentIdentity(name, width)", [name, width]
        )

    async def mount_environment_status_trigger(self, name: str) -> None:
        await self.page.evaluate("name => window.agentplaneVisual.mountEnvironmentStatusTrigger(name)", name)

    async def mount_environment_status(self, name: str, *, width: int) -> None:
        await self.page.evaluate(
            "([name, width]) => window.agentplaneVisual.mountEnvironmentStatus(name, width)", [name, width]
        )
        await expect(self.page.get_by_test_id("environment-environment-runtime-diagnostics")).to_be_attached()

    async def mount_debug_history(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.mountDebugHistory()")

    async def mount_message(
        self, *, width: int, author: Literal["user", "assistant"], text: str, streaming: bool = True
    ) -> None:
        await self.page.evaluate(
            "props => window.agentplaneVisual.mountMessage(props)",
            {"width": width, "author": author, "text": text, "streaming": streaming},
        )

    async def mount_reasoning(self, *, width: int, steps: list[str | ToolCall]) -> None:
        """Render reasoning Markdown and any adjacent tool calls as one history row."""
        await self.page.evaluate(
            "props => window.agentplaneVisual.mountReasoning(props)", {"width": width, "steps": steps}
        )

    async def mount_tool_run(self, *, width: int) -> None:
        await self.page.evaluate("width => window.agentplaneVisual.mountToolRun(width)", width)

    async def mount_shell_call(
        self, *, width: int, steps: list[Literal["containerList", "holdings", "failedScript", "streaming", "reasoning"]]
    ) -> None:
        await self.page.evaluate(
            "props => window.agentplaneVisual.mountShellCall(props)", {"width": width, "steps": steps}
        )

    async def mount_disclosure(
        self,
        *,
        nested: bool = False,
        short: bool = False,
        open: bool = True,
        wrapped_headings: bool = False,
        tool_output: bool = False,
        output_open: bool = True,
        before_output: bool = True,
        after_output: bool = True,
        following_section: bool = False,
    ) -> None:
        await self.page.evaluate(
            "props => window.agentplaneVisual.mountDisclosure(props)",
            {
                "nested": nested,
                "short": short,
                "open": open,
                "wrappedHeadings": wrapped_headings,
                "toolOutput": tool_output,
                "outputOpen": output_open,
                "beforeOutput": before_output,
                "afterOutput": after_output,
                "followingSection": following_section,
            },
        )
        await expect(self.page.locator("#app > *").first).to_be_attached()

    async def mount_action_presentations(self, *, sidebar_width: int, detail_width: int, mcp: bool) -> None:
        await self.page.evaluate(
            "([sidebar, detail, mcp]) => window.agentplaneVisual.mountActionPresentations(sidebar, detail, mcp)",
            [sidebar_width, detail_width, mcp],
        )
        await expect(self.page.locator("[data-action-visual=sidebar]")).to_be_attached()

    async def mount_operation_presentation(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.mountOperationPresentation()")
        await expect(self.page.locator("#operation-presentation-surface")).to_be_attached()

    async def age_outage(self, milliseconds: int) -> None:
        await self.page.evaluate("ms => window.agentplaneVisual.ageOutage(ms)", milliseconds)

    async def recovery(self, kind: Literal["messages", "tools", "quiet"]) -> None:
        await self.page.evaluate("kind => window.agentplaneVisual.recovery(kind)", kind)

    async def failed_turn(self, *, after_content: bool = False) -> None:
        await self.page.evaluate("after => window.agentplaneVisual.failedTurn(after)", after_content)

    async def show_action_preview(
        self,
        group: str,
        name: str,
        arguments: dict[str, object],
        summaries: dict[str, object] | None = None,
        *,
        presentation_contract: str = "",
    ) -> None:
        await self.page.evaluate(
            "([action, args, summaries]) => window.agentplaneVisual.showActionPreview(action, args, summaries)",
            [{"group": group, "name": name, "presentationContract": presentation_contract}, arguments, summaries],
        )

    async def show_action_receipt(
        self, group: str, name: str, arguments: dict[str, object], result: object, *, presentation_contract: str = ""
    ) -> None:
        await self.page.evaluate(
            "([action, args, result]) => window.agentplaneVisual.showActionReceipt(action, args, result)",
            [{"group": group, "name": name, "presentationContract": presentation_contract}, arguments, result],
        )

    async def set_flag(self, flag: Flag, on: bool = True) -> None:
        await self.page.evaluate("([flag, on]) => window.agentplaneVisual.set(flag, on)", [flag, on])

    async def publish(self, flag: Flag) -> None:
        """Enable a fixture change and notify the watches that expose it."""
        await self.page.evaluate("flag => window.agentplaneVisual.publish(flag)", flag)

    async def queue_create_response(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.queueCreateResponse()")

    async def project_queued_session(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.projectQueuedSession()")

    async def build(self, scene: Scene) -> None:
        await self.page.evaluate("scene => window.agentplaneVisual[scene]()", scene)

    async def remember_history_row_height(self, session_id: str, width: int, key: str, height: float) -> None:
        await self.page.evaluate(
            "([sessionId, width, key, height]) => window.agentplaneVisual.rememberHistoryRowHeight(sessionId, width, key, height)",
            [session_id, width, key, height],
        )

    async def enable_suspended_environment_wake_on_message(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.enableSuspendedEnvironmentWakeOnMessage()")

    async def record_dispatch_coverage_loss(self, session_id: str) -> None:
        await self.page.evaluate(
            "sessionId => window.agentplaneVisual.recordDispatchCoverageLoss(sessionId)", session_id
        )

    async def remember_dispatch(self, session_id: str = RUNNING_SESSION) -> None:
        await self.page.evaluate("sessionId => window.agentplaneVisual.rememberDispatch(sessionId)", session_id)

    async def remember_short_refused_wake(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.rememberShortRefusedWake()")

    async def remember_failed_and_unknown_dispatches(self) -> None:
        await self.page.evaluate("() => window.agentplaneVisual.rememberFailedAndUnknownDispatches()")
