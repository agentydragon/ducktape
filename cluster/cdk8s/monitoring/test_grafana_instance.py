"""Provisioning and datasource substitution for authored Grafana dashboards."""

import json
import re

import pytest_bazel
from cdk8s import App

from cluster.cdk8s.monitoring import grafana_instance


def test_embedded_dashboard_inputs_resolve_to_provisioned_datasource_uids(scratch_app: App) -> None:
    resources = grafana_instance.chart(scratch_app).to_json()
    datasource_uids = {
        doc["spec"]["datasource"]["uid"]
        for doc in resources
        if doc["kind"] == "GrafanaDatasource" and "uid" in doc["spec"]["datasource"]
    }
    for doc in resources:
        if doc["kind"] != "GrafanaDashboard" or "json" not in doc["spec"]:
            continue
        payload = doc["spec"]["json"]
        inputs = set(re.findall(r"\$\{(DS_\w+)\}", payload))
        mappings = {item["inputName"]: item["datasourceName"] for item in doc["spec"].get("datasources", [])}
        assert inputs == mappings.keys(), doc["metadata"]["name"]
        assert set(mappings.values()) <= datasource_uids
        for name, uid in mappings.items():
            payload = payload.replace("${" + name + "}", uid)
        dashboard = json.loads(payload)
        assert dashboard["uid"]
        panels = list(dashboard["panels"])
        while panels:
            panel = panels.pop()
            panels.extend(panel.get("panels", []))
            datasource = panel.get("datasource")
            if not datasource or datasource.get("type") not in {"prometheus", "loki"}:
                continue
            for target in panel.get("targets", []):
                assert target.get("datasource", datasource) == datasource, (
                    dashboard["uid"],
                    panel["id"],
                    target["refId"],
                )


def test_agentplane_dashboard_links_and_folder(scratch_app: App) -> None:
    resources = grafana_instance.chart(scratch_app).to_json()
    dashboards = {doc["metadata"]["name"]: doc["spec"] for doc in resources if doc["kind"] == "GrafanaDashboard"}
    pages = {
        "agentplane",
        "agentplane-code-mode",
        "agentplane-history",
        "agentplane-github-observer",
        "agentplane-postgres",
        "agentplane-environments",
        "agentplane-runtime-gateway",
        "agentplane-services",
        "agentplane-go-runtime",
    }
    for name in pages:
        assert dashboards[name]["folder"] == "Agentplane"
        dashboard = json.loads(dashboards[name]["json"])
        assert dashboard["uid"] == name
        assert {link["url"] for link in dashboard["links"] if link["keepTime"]} == {
            f"/d/{uid}" for uid in pages - {name}
        }
        panels = dashboard["panels"]
        assert len({p["id"] for p in panels}) == len(panels)
        assert len({(p["gridPos"]["x"], p["gridPos"]["y"]) for p in panels}) == len(panels)
        stacked = {
            p["title"]
            for p in panels
            if p["fieldConfig"]["defaults"].get("custom", {}).get("stacking", {}).get("mode") == "normal"
        }
        assert stacked
        if name == "agentplane-postgres":
            assert stacked == {
                "Statement WAL by database",
                "Statement full-page images by database",
                "Connections by database",
                "GitHub Observer · transactions by operation",
                *(
                    f"{section} · {metric}"
                    for section in ("Sampler", "History", "GitHub Observer", "Other databases")
                    for metric in ("WAL by table", "full-page images by table")
                ),
            }
        if name == "agentplane":
            assert "cnpg_sampler_wal" not in dashboards[name]["json"]
            assert "Stream throughput" not in stacked
        if name == "agentplane-github-observer":
            assert "Webhook traffic" not in stacked
            assert "Mailbox retries scheduled · 5 min" in stacked


if __name__ == "__main__":
    pytest_bazel.main()
