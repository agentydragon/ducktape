"""Staging credential sources, their readers, and their egress policies."""

from collections.abc import Callable
from typing import Any

import pytest
import pytest_bazel
from cdk8s import App, Chart

from cluster.cdk8s.agent_rbac_test_support import Permission, Rbac
from cluster.cdk8s.agentplane import gaffer_archive, staging
from cluster.cdk8s.agentplane.egress_credentials import STAGING_CREDENTIALS_NAMESPACE
from cluster.cdk8s.agentplane.egress_staging_credentials import (
    AIQUOTA_READ_POLICY,
    DASHBOARD_SPEND_READ_POLICY,
    GAFFER_CONTRIBUTE_POLICY,
    add_staging_egress_credentials,
)
from cluster.cdk8s.clickhouse import client as clickhouse
from cluster.cdk8s.testing.manifests import find_resource


@pytest.fixture(scope="module")
def credentials(scratch_app_factory: Callable[[], App]) -> list[dict[str, Any]]:
    chart = Chart(scratch_app_factory(), "credentials")
    add_staging_egress_credentials(chart, env=staging.ENV)
    return chart.to_json()


@pytest.mark.parametrize(
    ("credential", "source_namespace", "secret", "key"),
    [
        ("finance-agent-agentplane", "gitlab", "finance-agent-agentplane", "password"),
        ("finance-agent-haku", "gitlab", "finance-agent-haku", "password"),
        ("health-insurance-finance-agent", "gitlab", "health-insurance-finance-agent", "password"),
        ("haku-gitlab", "gitlab", "haku-gitlab", "token"),
        ("agentplane-postgres-read", "agentplane-staging", "postgres-agentplane-reader", "password"),
        ("plaid-postgres-read", "plaid-mcp", "plaid-mcp-db-readonly", "password"),
        ("postscanmail-read", "postscanmail-mcp", "postscanmail-mcp-api-key", "POSTSCANMAIL_API_KEY"),
        (
            clickhouse.AIQUOTA_HISTORY_CREDENTIALS,
            clickhouse.NAMESPACE,
            clickhouse.AIQUOTA_HISTORY_CREDENTIALS,
            clickhouse.PASSWORD_KEY,
        ),
    ],
)
def test_credential_copy_uses_a_scoped_source_reader(
    credentials: list[dict[str, Any]], credential: str, source_namespace: str, secret: str, key: str
) -> None:
    source = find_resource(credentials, "EgressCredential", credential)["spec"]["forProvider"]["source"]["secretRef"]
    copy = find_resource(credentials, "ExternalSecret", source["name"], namespace=STAGING_CREDENTIALS_NAMESPACE)["spec"]
    assert copy["target"].get("name", source["name"]) == source["name"]
    assert copy["data"] == [{"secretKey": source["key"], "remoteRef": {"key": secret, "property": key}}]
    ref = copy["secretStoreRef"]
    store = find_resource(credentials, ref["kind"], ref["name"])["spec"]
    assert store["conditions"] == [{"namespaces": [STAGING_CREDENTIALS_NAMESPACE]}]
    provider = store["provider"]["kubernetes"]
    assert provider["remoteNamespace"] == source_namespace
    assert provider["auth"]["serviceAccount"] == {"name": "external-creds-reader"}

    rbac = Rbac(resource for resource in credentials if resource["kind"] != "PolicySet")
    read = Permission(source_namespace, "", "secrets", "get", secret)
    readers: set[tuple[str, str | None, str]] = set()
    for binding in rbac.bindings:
        for grant in rbac.binding_rules(binding):
            if not grant.covers(Permission(source_namespace, "", "secrets", grant.verb, secret)):
                continue
            assert grant == read
            readers.update((s["kind"], s.get("namespace"), s["name"]) for s in binding["subjects"])
    assert readers == {("ServiceAccount", STAGING_CREDENTIALS_NAMESPACE, provider["auth"]["serviceAccount"]["name"])}


def test_private_archive_token_scope_and_redirect(credentials: list[dict[str, Any]], scratch_app: App) -> None:
    objects = gaffer_archive.chart(scratch_app).to_json()
    source = find_resource(objects, "GithubAccessToken", gaffer_archive.NAME)
    assert source["metadata"]["namespace"] == "flux-system"
    assert source["spec"]["repositories"] == ["gaffer-private"]
    assert source["spec"]["permissions"] == {"contents": "read"}
    external = find_resource(objects, "ExternalSecret", gaffer_archive.NAME)["spec"]
    assert external["dataFrom"][0]["sourceRef"]["generatorRef"]["name"] == source["metadata"]["name"]
    assert external["target"]["template"]["data"] == {"token": "{{ .token }}"}
    token = find_resource(credentials, "EgressCredential", gaffer_archive.NAME)["spec"]["forProvider"]["source"][
        "secretRef"
    ]
    assert token == {"name": external["target"]["name"], "key": "token"}
    rules = [
        grant["http"]
        for grant in find_resource(credentials, "PolicySet", gaffer_archive.NAME)["spec"]["forProvider"]["grants"]
    ]
    assert rules == [
        {
            "methods": ["GET"],
            "hosts": ["api.github.com"],
            "paths": ["/repos/agentydragon/gaffer-private/tarball/*"],
            "credentialRef": {"name": gaffer_archive.NAME},
        },
        {
            "methods": ["GET"],
            "hosts": ["codeload.github.com"],
            "paths": ["/agentydragon/gaffer-private/legacy.tar.gz/*"],
        },
    ]


def test_health_insurance_reader_can_fetch_git_and_lfs_but_not_push(credentials: list[dict[str, Any]]) -> None:
    name = "health-insurance-finance-agent"
    rules = [grant["http"] for grant in find_resource(credentials, "PolicySet", name)["spec"]["forProvider"]["grants"]]
    repo = "/agentydragon/health-insurance.git"
    assert {method: set(rule["paths"]) for rule in rules for method in rule["methods"]} == {
        "GET": {f"{repo}/info/refs", f"{repo}/gitlab-lfs/objects/**"},
        "POST": {f"{repo}/git-upload-pack", f"{repo}/info/lfs/objects/batch"},
    }
    assert all(rule["hosts"] == ["gitlab.allegedly.works"] for rule in rules)
    assert all(rule["credentialRef"] == {"name": name} for rule in rules)


def test_ducktape_contributor_is_fenced_to_the_repository_and_agent_branches(
    credentials: list[dict[str, Any]], scratch_app: App
) -> None:
    name = gaffer_archive.DUCKTAPE_CONTRIBUTOR_TOKEN
    objects = gaffer_archive.chart(scratch_app).to_json()
    for token_name, repo in ((name, "ducktape"), (gaffer_archive.CONTRIBUTOR_TOKEN, "gaffer-private")):
        token = find_resource(objects, "GithubAccessToken", token_name)["spec"]
        assert token["repositories"] == [repo]
        assert token["permissions"] == {"contents": "write", "pull_requests": "write"}
    credential = find_resource(credentials, "EgressCredential", name)["spec"]["forProvider"]
    assert credential["source"]["secretRef"] == {"name": name, "key": "token"}
    secret = find_resource(objects, "ExternalSecret", name)["spec"]
    assert secret["dataFrom"][0]["sourceRef"]["generatorRef"]["name"] == name
    assert secret["target"]["name"] == name

    policy = find_resource(credentials, "PolicySet", GAFFER_CONTRIBUTE_POLICY)
    git, api = [
        grant
        for grant in policy["spec"]["forProvider"]["grants"]
        for rule in grant.values()
        if rule.get("credentialRef") == {"name": name}
    ]
    agent_refs = "refs/heads/agent/*"
    assert set(git) == {"git"}
    assert git["git"]["repository"] == {
        "repositoryUrl": "https://github.com/agentydragon/ducktape.git",
        "fetch": True,
        "push": [{"refs": agent_refs, "operations": ["create", "forcePush", "delete"]}],
    }
    assert set(api) == {"github"}
    assert api["github"]["repository"] == {
        "repository": "agentydragon/ducktape",
        "credentialPrincipalId": "281469510",
        "pullRequests": {
            "read": True,
            "create": {"headRefs": [agent_refs]},
            "edit": {"author": "credentialPrincipal"},
            "close": {"author": "credentialPrincipal"},
        },
        "stacks": {
            "read": True,
            "create": True,
            "append": True,
            "unstack": True,
            "memberPullRequests": {"author": "credentialPrincipal", "headRefs": [agent_refs]},
        },
    }

    [gaffer_api] = [
        rule["github"]["repository"]
        for rule in policy["spec"]["forProvider"]["grants"]
        if "github" in rule and rule["github"]["credentialRef"] == {"name": gaffer_archive.CONTRIBUTOR_TOKEN}
    ]
    assert gaffer_api["stacks"] == api["github"]["repository"]["stacks"]


def test_aiquota_read_limits_egress_and_the_history_credential(credentials: list[dict[str, Any]]) -> None:
    rules = [
        grant["http"]
        for grant in find_resource(credentials, "PolicySet", AIQUOTA_READ_POLICY)["spec"]["forProvider"]["grants"]
    ]
    history = clickhouse.AIQUOTA_HISTORY_CREDENTIALS
    [history_rule] = [rule for rule in rules if rule.get("credentialRef") == {"name": history}]
    assert history_rule["hosts"] == [clickhouse.HTTP.fqdn]
    assert history_rule["clusterInternal"]
    assert history_rule["methods"] == ["GET"]
    assert history_rule["paths"] == ["/"]
    credential = find_resource(credentials, "EgressCredential", history)
    assert credential["spec"]["forProvider"]["targets"] == [{"header": "Authorization", "method": "basicPassword"}]

    quota_rules = [rule for rule in rules if rule.get("credentialRef") == {"name": AIQUOTA_READ_POLICY}]
    [public_rule] = [rule for rule in quota_rules if not rule.get("clusterInternal")]
    [internal_rule] = [rule for rule in quota_rules if rule.get("clusterInternal")]
    assert public_rule["hosts"] == ["dashboard.allegedly.works"]
    assert public_rule["methods"] == ["GET"]
    assert set(public_rule["paths"]) == {
        "/api/quota/v1/quotas",
        "/api/quota/v1/events",
        "/api/quota/v1/providers/*/raw",
        "/api/quota/v1/providers/*/prepaid-balance/raw",
    }
    assert internal_rule["hosts"] == ["dashboard.plaid-mcp.svc.cluster.local"]
    assert internal_rule["methods"] == ["GET"]
    assert set(internal_rule["paths"]) == {"/api/quota/v1/quotas", "/api/quota/v1/providers/*/raw"}


def test_dashboard_spend_grant_uses_a_separate_bearer_with_summary_only(credentials: list[dict[str, Any]]) -> None:
    quota = find_resource(credentials, "EgressCredential", AIQUOTA_READ_POLICY)["spec"]["forProvider"]
    spend = find_resource(credentials, "EgressCredential", DASHBOARD_SPEND_READ_POLICY)["spec"]["forProvider"]
    assert spend["source"] != quota["source"]
    assert spend["source"] == {"secretRef": {"name": "dashboard-spend-read-bearer", "key": "token"}}
    assert spend["targets"] == [{"header": "Authorization", "method": "schemeToken", "scheme": "Bearer"}]
    [rule] = [
        grant["http"]
        for grant in find_resource(credentials, "PolicySet", DASHBOARD_SPEND_READ_POLICY)["spec"]["forProvider"][
            "grants"
        ]
    ]
    assert rule["credentialRef"] == {"name": DASHBOARD_SPEND_READ_POLICY}
    assert rule["hosts"] == ["dashboard.allegedly.works"]
    assert rule["methods"] == ["GET"]
    assert set(rule["paths"]) == {"/api/spend/v2/view", "/api/spend/v2/events", "/api/spend/v1/pace-history"}


def test_plaid_postgres_rule_binds_exact_read_only_endpoint(credentials: list[dict[str, Any]]) -> None:
    name = "plaid-postgres-read"
    assert find_resource(credentials, "EgressCredential", name)["spec"]["forProvider"]["targets"] == [
        {"method": "postgresPassword"}
    ]
    assert [g["postgres"] for g in find_resource(credentials, "PolicySet", name)["spec"]["forProvider"]["grants"]] == [
        {
            "credentialRef": {"name": name},
            "endpoint": {
                "host": "plaid-mcp-db-rw.plaid-mcp.svc.cluster.local",
                "port": 5432,
                "databases": ["plaidmcp"],
                "username": "plaid_ro",
                "clusterInternal": True,
            },
        }
    ]
    ca_copy = find_resource(credentials, "ExternalSecret", "agentplane-plaid-postgres-ca", namespace="cert-manager")
    assert ca_copy["spec"]["data"] == [
        {"secretKey": "ca.crt", "remoteRef": {"key": "plaid-mcp-db-ca", "property": "ca.crt"}}
    ]


def test_agentplane_postgres_is_replica_only(credentials: list[dict[str, Any]]) -> None:
    name = "agentplane-postgres-read"
    credential = find_resource(credentials, "EgressCredential", name)["spec"]["forProvider"]
    assert credential["targets"] == [{"method": "postgresPassword"}]
    assert credential["source"] == {"secretRef": {"name": name, "key": "password"}}
    [rule] = [
        grant["postgres"] for grant in find_resource(credentials, "PolicySet", name)["spec"]["forProvider"]["grants"]
    ]
    assert rule == {
        "credentialRef": {"name": name},
        "endpoint": {
            "host": "postgres-ro.agentplane-staging.svc.cluster.local",
            "port": 5432,
            "databases": [
                "app",
                "actions",
                "egress",
                "mcp_edge",
                "notifications",
                "threads",
                "sandbox_service",
                "session_dispatcher",
                "central_sampler",
                "policy",
            ],
            "username": "agentplane_reader",
            "clusterInternal": True,
        },
    }
    ca_copy = find_resource(credentials, "ExternalSecret", "agentplane-staging-postgres-ca", namespace="cert-manager")
    assert ca_copy["spec"]["data"] == [
        {"secretKey": "ca.crt", "remoteRef": {"key": "postgres-ca", "property": "ca.crt"}}
    ]


if __name__ == "__main__":
    pytest_bazel.main()
