"""Build the Action screenshot suites with their provider's production renderer map."""

load("@bazel_skylib//rules:write_file.bzl", "write_file")
load("//agentplane/frontend:vitest.bzl", "agentplane_vitest_test")
load("//testing/frontend_visual:ts_visual_test.bzl", "visual_suite")

# Group, renderer module, exported map, owning Bazel target, browser shards.
_GROUPS = [
    ("actions", "audit_reads", "actionAuditPresentationGroup", "audit_reads", 1),
    ("egress_admin", "egress", "egressAdminPresentationGroup", "egress", 1),
    ("egress_rules", "egress", "egressRulesPresentationGroup", "egress", 1),
    ("environments", "environments/index", "environmentsPresentationGroup", "environments", 1),
    ("github", "github/index", "githubPresentationGroup", "github", 4),
    ("gmail", "gmail", "gmailPresentationGroup", "gmail", 1),
    ("google_calendar", "google_calendar", "googleCalendarPresentationGroup", "google_calendar", 1),
    ("grocy_sf", "grocy", "grocyPresentationGroup", "grocy", 3),
    ("history", "history/index", "historyPresentationGroup", "history", 1),
    ("history_wait", "history_wait", "historyWaitPresentationGroup", "history_wait", 1),
    ("home_assistant", "home_assistant/group", "homeAssistantPresentationGroup", "home_assistant_group", 5),
    ("kubernetes_admin", "kubernetes_admin/index", "kubernetesAdminPresentationGroup", "kubernetes_admin", 2),
    ("policy", "policy", "policyPresentationGroup", "policy", 1),
    ("sessions", "sessions/index", "sessionsPresentationGroup", "sessions", 1),
    ("ssh", "ssh/index", "sshPresentationGroup", "ssh", 1),
    ("tana", "tana", "tanaPresentationGroup", "tana", 1),
    ("threads", "threads", "threadsPresentationGroup", "threads", 1),
]
_CONTRACT_NAMESPACES = {"gmail": "contract:gmail", "grocy_sf": "contract:grocy", "github": "contract:github", "tana": "contract:tana", "google_calendar": "contract:google_calendar"}

# Reflected groups register under the service path their receipts record.
_RPC_SERVICES = {
    "actions": "/agentplane.action_service.ActionService",
    "egress_admin": "/agentplane.egress.EgressAdminService",
    "egress_rules": "/agentplane.egress.EgressRulesService",
    "environments": "/agentplane.environments.v1.EnvironmentService",
    "history": "/agentplane.history_service.HistoryService",
    "policy": "/agentplane.policy.v1.PolicyService",
    "sessions": "/agentplane.runner_gateway.dispatcher.SessionDispatcherService",
    "threads": "/agentplane.thread_service.api.threads.ThreadService",
}
VISUAL_ACTION_GROUPS = [_CONTRACT_NAMESPACES.get(group, _RPC_SERVICES.get(group, group)) for group, _, _, _, _ in _GROUPS]

# Spec dependencies beyond the shared presentation cases: native groups build their examples from these messages.
_SPEC_DEPS = {
    "actions": ["//agentplane/action_service/api:action_service_pb"],
    "egress_admin": ["//agentplane/egress/api:egress_admin_pb"],
    "egress_rules": ["//agentplane/egress/api:egress_rules_pb"],
    "environments": [":environment_fixtures", "//agentplane/controlplane/environments/api:environment_service_pb", "//agentplane/proto:volume_pb"],
    "history": ["//agentplane/history_service/api:history_service_pb", "//agentplane/proto:event_pb"],
    "home_assistant": [":manage_updates"],
    "policy": [":policy_fixtures", "//agentplane/policy/api:policy_service_pb"],
    "sessions": ["//agentplane/controlplane/session_dispatcher/api:session_dispatcher_pb", "//agentplane/proto:session_pb"],
    "threads": ["//agentplane/thread_service/api:threads_pb"],
}

def visual_groups():
    """Give each renderer group its own suite, with the same host components as the App."""
    for group, module, binding, target, shards in _GROUPS:
        entry = group + "_entry.js"
        route_fixture = {
            "environments": ("environment_fixtures", "environmentRoutes"),
            "policy": ("policy_fixtures", "policyRoutes"),
        }.get(group)
        fixtures = [":" + route_fixture[0]] if route_fixture else []
        imports = ['import { %s } from "./%s";' % (route_fixture[1], route_fixture[0])] if route_fixture else []
        routes = ", " + route_fixture[1] if route_fixture else ""
        write_file(
            name = group + "_entry",
            out = entry,
            content = [
                'import { installActionVisuals } from "./visual_harness";',
                'import { %s } from "../rendering/%s";' % (binding, module),
            ] + imports + ["installActionVisuals(new Map([%s])%s);" % (binding, routes)],
        )
        visual_suite(
            suite = group,
            title = "Agentplane: " + group.replace("_", " "),
            test_rule = agentplane_vitest_test,
            entry_point = entry,
            fixture_deps = [entry, ":visual_harness", "//agentplane/frontend/actions/rendering:" + target] + fixtures,
            spec_deps = [":presentation_cases"] + _SPEC_DEPS.get(group, []),
            shard_count = shards,
        )
