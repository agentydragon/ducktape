"""Build the Action screenshot suites with their provider's production renderer map."""

load("@bazel_skylib//rules:write_file.bzl", "write_file")
load("//agentplane/frontend:vitest.bzl", "agentplane_vitest_test")
load("//testing/frontend_visual:ts_visual_test.bzl", "visual_suite")

# Group, renderer module, exported map, owning Bazel target, browser shards.
_GROUPS = [
    ("environments", "environments/index", "environmentsPresentationGroup", "environments", 1),
    ("github", "github/index", "githubPresentationGroup", "github", 4),
    ("gmail", "gmail", "gmailPresentationGroup", "gmail", 1),
    ("google_calendar", "google_calendar", "googleCalendarPresentationGroup", "google_calendar", 1),
    ("grocy_sf", "grocy", "grocyPresentationGroup", "grocy", 3),
    ("history", "history/index", "historyPresentationGroup", "history", 1),
    ("history_wait", "history_wait", "historyWaitPresentationGroup", "history_wait", 1),
    ("home_assistant", "home_assistant/group", "homeAssistantPresentationGroup", "home_assistant_group", 5),
    ("kubernetes_admin", "kubernetes_admin/index", "kubernetesAdminPresentationGroup", "kubernetes_admin", 2),
    ("sandbox", "sandbox", "sandboxPresentationGroup", "sandbox", 1),
    ("sessions", "sessions/index", "sessionsPresentationGroup", "sessions", 1),
    ("ssh", "ssh/index", "sshPresentationGroup", "ssh", 1),
    ("tana", "tana", "tanaPresentationGroup", "tana", 1),
]
_CONTRACT_NAMESPACES = {"gmail": "contract:gmail", "grocy_sf": "contract:grocy", "github": "contract:github", "tana": "contract:tana", "google_calendar": "contract:google_calendar"}

# Reflected groups register under the service path their receipts record.
_RPC_SERVICES = {
    "environments": "/agentplane.environments.v1.EnvironmentService",
    "history": "/agentplane.history_service.HistoryService",
    "sessions": "/agentplane.runner_gateway.dispatcher.SessionDispatcherService",
}
VISUAL_ACTION_GROUPS = [_CONTRACT_NAMESPACES.get(group, _RPC_SERVICES.get(group, group)) for group, _, _, _, _ in _GROUPS]

# Spec dependencies beyond the shared presentation cases: native groups build their examples from these messages.
_SPEC_DEPS = {
    "environments": ["//agentplane/controlplane/environments/api:environment_service_pb", "//agentplane/proto:volume_pb"],
    "history": ["//agentplane/history_service/api:history_service_pb", "//agentplane/proto:event_pb"],
    "home_assistant": [":manage_updates"],
    "sessions": ["//agentplane/controlplane/session_dispatcher/api:session_dispatcher_pb", "//agentplane/proto:session_pb"],
}

def visual_groups():
    """Give each renderer group its own suite, with the same host components as the App."""
    for group, module, binding, target, shards in _GROUPS:
        entry = group + "_entry.js"
        write_file(
            name = group + "_entry",
            out = entry,
            content = [
                'import { installActionVisuals } from "./visual_harness";',
                'import { %s } from "../rendering/%s";' % (binding, module),
                "installActionVisuals(new Map([%s]));" % binding,
            ],
        )
        visual_suite(
            suite = group,
            title = "Agentplane: " + group.replace("_", " "),
            test_rule = agentplane_vitest_test,
            entry_point = entry,
            fixture_deps = [entry, ":visual_harness", "//agentplane/frontend/actions/rendering:" + target],
            spec_deps = [":presentation_cases"] + _SPEC_DEPS.get(group, []),
            shard_count = shards,
        )
