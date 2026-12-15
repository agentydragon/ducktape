"""Commit to CI feedback dashboard."""

from collections.abc import Sequence
from textwrap import dedent

from grafana_foundation_sdk.models import common, dashboard, text

from cluster.cdk8s.monitoring.dashboards.foundation import (
    field_override,
    postgres_datasource,
    postgres_query,
    series_options,
)

_FEEDBACK_CTE = dedent("""\
        WITH feedback AS (
          SELECT *
          FROM cdviz.ci_feedback($__timeFrom(), $__timeTo())
          WHERE (
            ${scope:sqlstring} = 'all'
            OR (${scope:sqlstring} = 'PR' AND pr IS NOT NULL)
            OR (${scope:sqlstring} = 'devel' AND pr IS NULL AND branch IN ('devel', 'main'))
          )
            AND (${clock:sqlstring} = 'all' OR clock = ${clock:sqlstring})
        )""").strip("\n")


def _feedback_query(body: str, *, ctes: str = "") -> str:
    select = dedent(body).strip("\n")
    extra_ctes = dedent(ctes).strip("\n")
    return f"{_FEEDBACK_CTE}{extra_ctes}\n{select}"


def _feedback_select(projections: Sequence[str], tail: str, *, ctes: str = "") -> str:
    return _feedback_query("SELECT\n  " + ",\n  ".join(projections) + "\n" + dedent(tail).strip(), ctes=ctes)


_DEFAULT_COLUMN_WIDTH = 120


def _column(
    name: str, title: str, *, unit: str = "short", decimals: int = 0, width: int = _DEFAULT_COLUMN_WIDTH
) -> dashboard.DashboardFieldConfigSourceOverrides:
    return field_override(name, {"unit": unit, "decimals": decimals, "displayName": title, "custom.width": width})


def _table_fields(overrides: list[dashboard.DashboardFieldConfigSourceOverrides]) -> dashboard.FieldConfigSource:
    return dashboard.FieldConfigSource(
        defaults=dashboard.FieldConfig(
            unit="short", decimals=1, custom=common.TableFieldOptions(width=_DEFAULT_COLUMN_WIDTH, min_width=80)
        ),
        overrides=overrides,
    )


_VERDICT_PERCENTILES = (50, 90, 99)
_COLOR_PERCENTILES = (50, 90)


def _latency_columns(quantiles: tuple[int, ...]) -> list[dashboard.DashboardFieldConfigSourceOverrides]:
    return [
        _column("n", "Heads (N)"),
        *[_column(f"p{quantile}_seconds", f"P{quantile}", unit="s", decimals=1) for quantile in quantiles],
    ]


_VERDICT_OBSERVED = "first_verdict IN ('red', 'green') AND first_verdict_seconds IS NOT NULL"
_TREND_SERIES = (("red", 50, "#F2495C"), ("red", 90, "#FF9830"), ("green", 50, "#73BF69"), ("green", 90, "#56A64B"))


def _percentile(column: str, quantile: int, *, where: str | None = None) -> str:
    expression = f"PERCENTILE_CONT({quantile / 100:.2f}) WITHIN GROUP (ORDER BY {column})"
    return expression + (f" FILTER (WHERE {where})" if where is not None else "")


def _latency_projections(column: str, quantiles: tuple[int, ...], *, where: str | None = None) -> list[str]:
    return [f"{_percentile(column, q, where=where)} AS p{q}_seconds" for q in quantiles]


def _timed_rates_query() -> str:
    age = "$__timeTo()::timestamptz - feedback.arrived_at"
    threshold = "limits.seconds * INTERVAL '1 second'"
    eligible = f"{age} >= {threshold}"
    denominator = f"NULLIF(COUNT(*) FILTER (WHERE {eligible}), 0)"
    projections = [
        "limits.label",
        f"COUNT(*) FILTER (WHERE {eligible}) AS eligible_heads",
        f"COUNT(*) FILTER (WHERE {age} < {threshold}) AS still_observing",
    ]
    for predicate, count_name, rate_name in (
        (
            "feedback.first_verdict IN ('red', 'green') AND feedback.first_verdict_seconds <= limits.seconds",
            "heads_with_verdict",
            "verdict_rate_percent",
        ),
        ("feedback.green_seconds <= limits.seconds", "heads_green", "green_rate_percent"),
    ):
        count = f"COUNT(*) FILTER (WHERE {eligible} AND {predicate})"
        projections.extend((f"{count} AS {count_name}", f"100.0 * {count} / {denominator} AS {rate_name}"))
    return _feedback_select(
        projections,
        """\
            FROM feedback
            CROSS JOIN limits
            GROUP BY limits.label, limits.seconds
            ORDER BY limits.seconds
            """,
        ctes="""\
            , limits(label, seconds) AS (
              VALUES ('5 minutes'::text, 300), ('10 minutes'::text, 600), ('20 minutes'::text, 1200)
            )
            """,
    )


def _choice_variable(
    name: str,
    label: str,
    description: str,
    choices: tuple[tuple[str, str], ...],
    selected: str,
    *,
    allow_custom_value: bool = True,
) -> dashboard.VariableModel:
    return dashboard.VariableModel(
        type_val=dashboard.VariableType.CUSTOM,
        name=name,
        label=label,
        description=description,
        hide=dashboard.VariableHide.DONT_HIDE,
        query=", ".join(text if text == value else f"{text} : {value}" for text, value in choices),
        current=dashboard.VariableOption(text={value: text for text, value in choices}[selected], value=selected),
        options=[
            dashboard.VariableOption(text=text, value=value, selected=value == selected) for text, value in choices
        ],
        allow_custom_value=allow_custom_value,
    )


def build_dashboard() -> dashboard.Dashboard:
    return dashboard.Dashboard(
        uid="ci-commit-feedback",
        title="Commit to CI feedback",
        description="Exact-head PR feedback clocks, required-gate policy replay, and censored outcomes. Completion timestamps are not check-query or agent-delivery timestamps.",
        tags=["ci", "ci-feedback", "github-actions"],
        timezone="utc",
        editable=False,
        time=dashboard.DashboardDashboardTime(from_val="now-24h"),
        refresh="1m",
        version=1,
        panels=[
            dashboard.Panel(
                type_val="text",
                id_val=1,
                title="How to read these clocks",
                grid_pos=dashboard.GridPos(h=6, w=24),
                options=text.Options(
                    content="Each row is one head occurrence in the arrival cohort. **PR head event** starts at GitHub\u2019s PR opening or head-change timestamp: a proxy, not the commit\u2019s actual push time. **Workflow creation proxy** starts at the first observed workflow. Select one clock for comparable percentiles.\n\nResults use job completion timestamps, before webhook or agent delivery. Each verdict uses the **required checks last observed at that time**. Rule changes are visible at the next poll. Full merge eligibility also depends on factors such as reviews and conflicts. Missing results remain pending or unknown. Timed rates include censored heads in their denominators; younger heads are still observing. Blank timings mean no sample."
                ),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=2,
                targets=[
                    postgres_query(
                        sql=_feedback_select(
                            [
                                f"COUNT(*) FILTER (WHERE {_VERDICT_OBSERVED}) AS n",
                                *_latency_projections(
                                    "first_verdict_seconds", _VERDICT_PERCENTILES, where=_VERDICT_OBSERVED
                                ),
                            ],
                            "FROM feedback",
                        ),
                        ref_id="feedback_2",
                    )
                ],
                title="First verdict latency",
                description="P50/P90/P99 from arrival to the first red or green verdict. N counts only heads with a verdict; null quantiles with N=0 are intentionally blank, not zero.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(h=5, y=6),
                field_config=_table_fields(_latency_columns(_VERDICT_PERCENTILES)),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=3,
                targets=[
                    postgres_query(
                        sql=_feedback_select(
                            [
                                "verdicts.verdict",
                                "COUNT(latencies.seconds) AS n",
                                *_latency_projections("latencies.seconds", _COLOR_PERCENTILES),
                            ],
                            """\
                                FROM verdicts
                                LEFT JOIN latencies
                                  ON latencies.verdict = verdicts.verdict
                                  AND latencies.seconds IS NOT NULL
                                GROUP BY verdicts.verdict
                                ORDER BY CASE verdicts.verdict WHEN 'red' THEN 1 ELSE 2 END
                                """,
                            ctes="""\
                                , verdicts(verdict) AS (VALUES ('red'::text), ('green'::text)), latencies AS (
                                  SELECT samples.verdict, samples.seconds
                                  FROM feedback
                                  CROSS JOIN LATERAL (VALUES
                                    ('red'::text, feedback.red_seconds),
                                    ('green'::text, feedback.green_seconds)
                                  ) AS samples(verdict, seconds)
                                )
                                """,
                        ),
                        ref_id="feedback_3",
                    )
                ],
                title="First red vs first green",
                description="Independent first-red and first-green clocks, so a recovered head contributes to both. N counts heads with that observed timestamp; absent samples stay blank.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(h=5, x=12, y=6),
                field_config=_table_fields(
                    [*_latency_columns(_COLOR_PERCENTILES), field_override("verdict", {"displayName": "Verdict type"})]
                ),
            ),
            dashboard.Panel(
                type_val="timeseries",
                id_val=4,
                targets=[
                    postgres_query(
                        sql=_feedback_select(
                            [
                                "GREATEST(DATE_BIN(${bucket:sqlstring}::interval, arrived_at, TIMESTAMPTZ '2000-01-03 00:00:00+00'), $__timeFrom()::timestamptz) AS time",
                                *[
                                    f'{_percentile("first_verdict_seconds", q, where=f"first_verdict = '{verdict}' AND first_verdict_seconds IS NOT NULL")} AS "{verdict.title()} p{q}"'
                                    for verdict, q, _ in _TREND_SERIES
                                ],
                            ],
                            """\
                                FROM feedback
                                WHERE first_verdict_seconds IS NOT NULL
                                GROUP BY 1
                                ORDER BY 1
                                """,
                        ),
                        ref_id="feedback_4",
                        format="time_series",
                    )
                ],
                title="First-verdict latency (${bucket:text} buckets)",
                description="Arrival cohorts grouped by Bucket size, aligned to UTC midnight with weeks beginning Monday. Only observed red/green verdicts contribute; missing buckets mean no samples, not zero latency. The first partial bucket is plotted at the range start so large buckets remain visible.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(w=16, y=11),
                options=series_options(sort=common.SortOrder.ASCENDING),
                field_config=dashboard.FieldConfigSource(
                    defaults=dashboard.FieldConfig(
                        unit="s",
                        decimals=1,
                        custom=common.GraphFieldConfig(
                            draw_style=common.GraphDrawStyle.LINE, line_width=2, show_points=common.VisibilityMode.AUTO
                        ),
                    ),
                    overrides=[
                        field_override(f"{verdict.title()} p{q}", {"color": {"mode": "fixed", "fixedColor": color}})
                        for verdict, q, color in _TREND_SERIES
                    ],
                ),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=5,
                targets=[
                    postgres_query(
                        sql=_feedback_query(
                            """\
                                SELECT state, COUNT(*) AS heads
                                FROM feedback
                                GROUP BY state
                                ORDER BY CASE state
                                  WHEN 'green' THEN 1
                                  WHEN 'red' THEN 2
                                  WHEN 'pending' THEN 3
                                  WHEN 'cancelled' THEN 4
                                  WHEN 'superseded' THEN 5
                                  ELSE 6
                                END
                                """
                        ),
                        ref_id="feedback_5",
                    )
                ],
                title="Head outcomes",
                description="Counts by exact-head state in the arrival cohort. Canceled and superseded are separate from red/green verdicts; pending and unknown remain visible.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(w=8, x=16, y=11),
                field_config=_table_fields(
                    [_column("heads", "Heads"), field_override("state", {"displayName": "Outcome"})]
                ),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=6,
                targets=[postgres_query(sql=_timed_rates_query(), ref_id="feedback_6")],
                title="Verdict / green within 5 / 10 / 20 minutes",
                description="Both rates use every head at least the threshold old as of the dashboard end, including censored heads. Still-observing counts arrivals younger than that threshold. Verdict counts first red or green; green counts heads with observed all-required-gates green. Empty denominators have blank rates, not 0%.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(h=6, w=24, y=20),
                field_config=_table_fields(
                    [
                        field_override("label", {"displayName": "Window"}),
                        _column("eligible_heads", "Eligible"),
                        _column("still_observing", "Still observing", width=150),
                        _column("verdict_rate_percent", "Verdict %", unit="percent"),
                        _column("green_rate_percent", "Green %", unit="percent"),
                        field_override("heads_with_verdict", {"custom.hidden": True}),
                        field_override("heads_green", {"custom.hidden": True}),
                    ]
                ),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=7,
                targets=[
                    postgres_query(
                        sql=_feedback_query(
                            """\
                                SELECT
                                  COUNT(*) AS heads,
                                  MAX(policy_observed_at) AS latest_observed_policy_replay,
                                  COUNT(*) FILTER (WHERE policy_observed_at IS NOT NULL) AS policy_snapshot_heads,
                                  COUNT(*) FILTER (
                                    WHERE policy_observed_at IS NOT NULL
                                      AND required_gates > 0
                                      AND observed_gates = required_gates
                                  ) AS fully_observed_gate_heads,
                                  COUNT(*) FILTER (
                                    WHERE missing_gates IS NOT NULL AND BTRIM(missing_gates) <> ''
                                  ) AS heads_with_named_missing_gates,
                                  COUNT(*) FILTER (WHERE policy_observed_at IS NULL) AS heads_without_policy
                                FROM feedback
                                """
                        ),
                        ref_id="feedback_7",
                    )
                ],
                title="Required-policy replay coverage",
                description="The policy timestamp is the last poll before the head was superseded or the window ended. Coverage counts describe that policy. A head can have all gates observed and still be waiting for a result. The recent-head table shows the exact missing gate names.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(h=4, w=24, y=26),
                field_config=_table_fields(
                    [
                        _column("heads", "Heads", width=85),
                        _column("latest_observed_policy_replay", "Policy observed at", unit="dateTimeAsIso", width=200),
                        _column("fully_observed_gate_heads", "All gates observed", width=165),
                        _column("heads_with_named_missing_gates", "Missing results", width=150),
                        _column("heads_without_policy", "No policy snapshot", width=165),
                        field_override("policy_snapshot_heads", {"custom.hidden": True}),
                    ]
                ),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=8,
                targets=[
                    postgres_query(
                        sql=_feedback_query(
                            """\
                                SELECT
                                  arrived_at AS "Arrived",
                                  pr AS "PR",
                                  LEFT(head_sha, 10) AS "Head SHA",
                                  state AS "State",
                                  first_verdict AS "First verdict",
                                  ROUND(first_verdict_seconds::numeric, 1) AS "Verdict seconds",
                                  ROUND(red_seconds::numeric, 1) AS "Red seconds",
                                  ROUND(green_seconds::numeric, 1) AS "Green seconds",
                                  observed_gates::text || '/' || required_gates::text AS "Gates",
                                  clock AS "Arrival clock",
                                  missing_gates AS "Missing gates",
                                  repository AS "Repository",
                                  url AS "URL"
                                FROM feedback
                                ORDER BY arrived_at DESC
                                LIMIT 50
                                """
                        ),
                        ref_id="feedback_8",
                    )
                ],
                title="Recent exact-head feedback",
                description="One row per head, newest arrival first. First, Red and Green show elapsed time to the first verdict, first failure and first full pass. Blanks mean no observation. Gates shows observed / required. Open the PR or commit for details.",
                datasource=postgres_datasource(),
                grid_pos=dashboard.GridPos(h=10, w=24, y=30),
                field_config=_table_fields(
                    [
                        field_override(
                            "URL",
                            {"links": [{"title": "Open PR or commit", "url": "${__value.raw}"}], "custom.hidden": True},
                        ),
                        field_override(
                            "Head SHA",
                            {
                                "custom.width": 110,
                                "unit": "string",
                                "decimals": 0,
                                "links": [
                                    {"title": "Open commit", "url": '${__data.fields["URL"]}', "targetBlank": True}
                                ],
                                "displayName": "Commit",
                            },
                        ),
                        field_override(
                            "Missing gates",
                            {"custom.width": 155, "custom.cellOptions": common.TableAutoCellOptions(wrap_text=True)},
                        ),
                        field_override("Repository", {"custom.hidden": True}),
                        field_override(
                            "PR",
                            {
                                "unit": "short",
                                "decimals": 0,
                                "custom.width": 64,
                                "links": [
                                    {
                                        "title": "Open pull request",
                                        "url": 'https://github.com/${__data.fields["Repository"]}/pull/${__value.raw}',
                                        "targetBlank": True,
                                    }
                                ],
                            },
                        ),
                        field_override("Arrived", {"custom.width": 166}),
                        field_override(
                            "State",
                            {
                                "custom.width": 105,
                                "custom.cellOptions": {"type": "color-text"},
                                "mappings": [
                                    {
                                        "type": "value",
                                        "options": {
                                            "green": {"text": "green", "color": "green"},
                                            "red": {"text": "red", "color": "red"},
                                            "pending": {"text": "pending", "color": "yellow"},
                                            "cancelled": {"text": "cancelled", "color": "gray"},
                                            "superseded": {"text": "superseded", "color": "purple"},
                                            "unknown": {"text": "unknown", "color": "gray"},
                                        },
                                    }
                                ],
                            },
                        ),
                        field_override("First verdict", {"displayName": "Verdict", "custom.width": 75}),
                        _column("Verdict seconds", "First", unit="s", decimals=1, width=76),
                        _column("Red seconds", "Red", unit="s", decimals=1, width=76),
                        _column("Green seconds", "Green", unit="s", decimals=1, width=76),
                        field_override("Gates", {"unit": "string", "custom.width": 60}),
                        field_override(
                            "Arrival clock",
                            {
                                "displayName": "Clock",
                                "custom.width": 105,
                                "custom.cellOptions": common.TableAutoCellOptions(wrap_text=True),
                            },
                        ),
                    ]
                ),
            ),
        ],
        templating=dashboard.DashboardDashboardTemplating(
            list_val=[
                _choice_variable(
                    "scope",
                    "Scope",
                    "PR includes heads with an associated PR number; devel includes unassociated devel/main branch heads; all also includes unknown PR associations.",
                    (("PR", "PR"), ("devel", "devel"), ("all", "all")),
                    "PR",
                ),
                _choice_variable(
                    "clock",
                    "Clock",
                    "Default to the observed PR head event clock. Choose Workflow creation proxy for fallback-only comparisons; all pools both clocks and is a descriptive mixed-clock view.",
                    (
                        ("PR head event", "PR head event"),
                        ("Workflow creation proxy", "Workflow creation proxy"),
                        ("all", "all"),
                    ),
                    "PR head event",
                ),
                _choice_variable(
                    "bucket",
                    "Bucket size",
                    "Arrival-cohort size for the latency trend. Other panels use the full selected time range.",
                    (
                        ("1m", "1 minute"),
                        ("5m", "5 minutes"),
                        ("15m", "15 minutes"),
                        ("30m", "30 minutes"),
                        ("1h", "1 hour"),
                        ("3h", "3 hours"),
                        ("6h", "6 hours"),
                        ("12h", "12 hours"),
                        ("1d", "1 day"),
                        ("1w", "1 week"),
                    ),
                    "1 hour",
                    allow_custom_value=False,
                ),
            ]
        ),
    )
