"""Factories for PrometheusRule rule variants and named groups."""

from __future__ import annotations

from collections.abc import Mapping, Sequence

from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import (
    PrometheusRuleSpecGroups,
    PrometheusRuleSpecGroupsRules,
    PrometheusRuleSpecGroupsRulesExpr,
)


class Rule:
    """`PrometheusRuleSpecGroupsRules`'s real variant shapes, both used by this repo: `alert`
    (fires when `expr` holds for `for_`) and `record` (precomputes `expr` under a new series
    name, never fires). Prometheus treats the two as mutually exclusive; the CRD schema doesn't
    enforce that, so build through here rather than the raw generated struct.

    `summary`/`description` are the two annotation keys nearly every alerting rule in this repo
    sets -- Prometheus/Alertmanager's own convention, not a ducktape one -- so they're named
    kwargs; `annotations` stays open for anything else (e.g. `runbook_url`).
    """

    @staticmethod
    def alert(
        name: str,
        expr: str,
        *,
        for_: str | None = None,
        keep_firing_for: str | None = None,
        labels: Mapping[str, str] | None = None,
        summary: str | None = None,
        description: str | None = None,
        annotations: Mapping[str, str] | None = None,
    ) -> PrometheusRuleSpecGroupsRules:
        merged_annotations = dict(annotations) if annotations else {}
        if summary is not None:
            merged_annotations["summary"] = summary
        if description is not None:
            merged_annotations["description"] = description
        return PrometheusRuleSpecGroupsRules(
            alert=name,
            expr=PrometheusRuleSpecGroupsRulesExpr.from_string(expr),
            for_=for_,
            keep_firing_for=keep_firing_for,
            labels=dict(labels) if labels else None,
            annotations=merged_annotations or None,
        )

    @staticmethod
    def record(name: str, expr: str, *, labels: Mapping[str, str] | None = None) -> PrometheusRuleSpecGroupsRules:
        return PrometheusRuleSpecGroupsRules(
            record=name,
            expr=PrometheusRuleSpecGroupsRulesExpr.from_string(expr),
            labels=dict(labels) if labels else None,
        )


def group(name: str, rules: Sequence[PrometheusRuleSpecGroupsRules]) -> PrometheusRuleSpecGroups:
    return PrometheusRuleSpecGroups(name=name, rules=list(rules))
