"""Build the system-test deployment without external OAuth fixture servers."""

from dataclasses import asdict, replace

from google.protobuf import duration_pb2

from agentplane.system_tests.deployment import fixture_chart, fixture_database, fixture_finalization
from agentplane.system_tests.deployment.rendered_fixture import (
    MODEL_PLACEHOLDERS,
    OPERATOR_TOKEN_KEY_PLACEHOLDER,
    PLACEHOLDERS,
    Backend,
    EnvironmentRuntime,
    RenderedFixture,
    SelectedModelIds,
)
from cluster.cdk8s.agentplane.environment import EnvironmentOwnership, ExposedServiceKey
from cluster.cdk8s.agentplane.service_database import Database

# Crash suites wait for a killed controller's Environment claims to expire; the deployed 120 s claim only adds
# idle time. A pass renews its claim when it starts, then requeues after a third of the claim: a 40 s claim
# over 10 s passes keeps about 16 s of renewal headroom, above the 5-13 s RBE disk stalls seen in envtest.
SHORT_ENVIRONMENT_CLAIMS = EnvironmentOwnership(
    writer_timeout=duration_pb2.Duration(seconds=10), duration=duration_pb2.Duration(seconds=40)
)


def render(
    *,
    runtime: EnvironmentRuntime,
    backend: Backend,
    include_app: bool,
    include_mcp_edge: bool = False,
    include_central_sampler: bool = False,
    include_history: bool = True,
    include_observer: bool = False,
    guest_root_host_disk: bool = False,
    short_environment_claims: bool = False,
) -> RenderedFixture:
    if not include_history and (include_app or include_mcp_edge or include_central_sampler):
        raise ValueError("App, MCP Edge and central sampler fixtures require History")
    models = MODEL_PLACEHOLDERS[backend]
    if include_central_sampler:
        if backend is not Backend.LOCAL_MODEL:
            raise ValueError("central sampler fixtures require the scripted model backend")
        routes = fixture_chart.LOCAL_MODEL_ROUTES_WITH_SAMPLER
    elif backend is Backend.LOCAL_MODEL:
        routes = fixture_chart.LOCAL_MODEL_ROUTES
    else:
        routes = fixture_chart.PUBLIC_LITELLM_ROUTES

    operator_oidc = fixture_chart.operator_oidc()
    app_props = (
        fixture_chart.app_props(
            routes=routes,
            operator_oidc=operator_oidc,
            operator_token_key=OPERATOR_TOKEN_KEY_PLACEHOLDER,
            app_origin=fixture_chart.APP_ORIGIN,
        )
        if include_app
        else None
    )
    sampler_props = fixture_chart.central_sampler_props(routes.central_sampler) if include_central_sampler else None
    action_props = fixture_chart.actions_props(
        operator_oidc=operator_oidc if include_app else None,
        oauth_secret_items=("client-secret",) if include_app else (),
        central_sampler_session_delegation=include_central_sampler,
    )
    if include_central_sampler:
        action_props = replace(
            action_props, exposed_services=action_props.exposed_services | {ExposedServiceKey.EXECUTOR}
        )
    if not include_history:
        # The Pod platform suite uses real sandbox Actions and Dispatcher reads without launching a Session.
        action_props = replace(
            action_props,
            exposed_services=action_props.exposed_services - {ExposedServiceKey.SESSIONS, ExposedServiceKey.HISTORY},
            history_wait=None,
        )
    env = fixture_chart.environment(
        runtime=runtime,
        routes=routes,
        app=app_props,
        central_sampler=sampler_props,
        actions=action_props,
        mcp_edge=fixture_chart.mcp_edge_props(operator_oidc=operator_oidc, oauth_secret_name=None),
    )
    if short_environment_claims:
        env = replace(env, environment_ownership=SHORT_ENVIRONMENT_CLAIMS)

    chart = fixture_chart.new_chart(env)
    databases = list(fixture_chart.BACKEND_DATABASES)
    if not include_history:
        databases.remove(Database.HISTORY)
    if not include_observer:
        databases.remove(Database.GITHUB_OBSERVER)
    if include_app:
        databases.append(Database.APP)
    if include_mcp_edge:
        databases.append(Database.MCP_EDGE)
    if include_central_sampler:
        databases.append(Database.CENTRAL_SAMPLER)
    fixture_database.add_database(chart, namespace=env.namespace, databases=databases)
    fixture_chart.add_fixture_pki(chart, env, **asdict(PLACEHOLDERS))
    if not include_app:
        fixture_chart.add_native_test_client(chart, env)
    fixture_chart.add_backend_services(
        chart,
        env,
        models=models,
        include_history=include_history,
        include_observer=include_observer,
        platform_callers=fixture_chart.APP_CALLERS if include_app else fixture_chart.NATIVE_CALLERS,
    )
    sampler = fixture_chart.add_central_sampler(chart, env) if include_central_sampler else None
    app = fixture_chart.add_app(chart, env) if include_app else None
    if include_mcp_edge:
        fixture_chart.add_mcp_edge(chart, env)

    runner = fixture_chart.add_pod_setup(chart, env)
    if runtime is EnvironmentRuntime.KUBEVIRT:
        fixture_chart.add_vm_setup(chart, env, runner, guest_root_host_disk=guest_root_host_disk)
    boxes = fixture_chart.add_command_templates(chart, env)
    fixture_chart.add_svid_box_template(boxes, env)
    fixture_chart.add_model_credentials(chart, env, models=models)
    fixture_chart.add_policy_controller(chart, env, include_observer=include_observer)
    selected_model_ids = SelectedModelIds(
        claude=routes.claude[0].id,
        codex=routes.codex[0].id,
        central_sampler=routes.central_sampler[0].id if routes.central_sampler else None,
    )
    return fixture_finalization.finalize_fixture(
        chart, env, models, selected_model_ids=selected_model_ids, app=app, central_sampler=sampler
    )
