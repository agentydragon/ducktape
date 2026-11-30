"""Runs API routes for triggering and monitoring agent runs.

Read endpoints use agent credential passthrough - RLS policies filter results
based on the caller's database role. Write endpoints (validation triggers)
require admin access. Critic run endpoint (POST /critic) requires critic_run_access ACL.
"""

from __future__ import annotations

import logging
from collections import defaultdict
from datetime import UTC, datetime
from enum import StrEnum
from typing import Annotated, Any, Literal
from uuid import UUID

from fastapi import APIRouter, HTTPException
from pydantic import BaseModel, Field, model_validator
from sqlalchemy import String, case, cast, func

from openai_utils.api_shape import LLMApiShape
from props.backend.auth import CallerDb
from props.backend.loki import fetch_run_logs, run_log_window
from props.core.agent_types import AgentType, TypeConfig
from props.core.models.examples import ExampleKind
from props.core.splits import Split
from props.db.models import (
    AgentRun,
    AgentRunStatus,
    FileSetMember,
    GradingEdge,
    GradingTarget,
    LLMRequest,
    LLMRunCost,
    RecallByRun,
    ReportedIssue,
    Snapshot,
)
from props.db.snapshots import LocationAnchor

router = APIRouter()
logger = logging.getLogger(__name__)


class RunSortKey(StrEnum):
    """Fields that the run list endpoint can order by."""

    AGENT_RUN_ID = "agent_run_id"
    IMAGE_DIGEST = "image_digest"
    SPLIT = "split"
    MODEL = "model"
    STATUS = "status"
    CREATED_AT = "created_at"


class RunSortDirection(StrEnum):
    ASC = "asc"
    DESC = "desc"


class ActiveRunInfo(BaseModel):
    agent_run_id: UUID
    image_digest: str
    model: str
    status: AgentRunStatus
    created_at: datetime


class ActiveRunsResponse(BaseModel):
    runs: list[ActiveRunInfo]


class ChildRunInfo(BaseModel):
    """Brief info about a child agent run."""

    agent_run_id: UUID
    agent_type: AgentType
    status: AgentRunStatus


class GraderRunInfo(BaseModel):
    """Info about a grader run that graded this critic."""

    agent_run_id: UUID
    status: AgentRunStatus
    grading_edges: list[GradingEdgeInfo] = Field(description="This grader's output edges")


class GradingEdgeInfo(BaseModel):
    """Individual grading edge for API response."""

    critique_issue_id: str
    target: GradingTarget
    rationale: str


class ReportedIssueOccurrenceInfo(BaseModel):
    """Occurrence of a reported issue."""

    occurrence_id: int
    note: str | None
    locations: list[LocationAnchor]


class ReportedIssueInfo(BaseModel):
    """Issue reported by a critic run."""

    issue_id: str
    rationale: str
    occurrences: list[ReportedIssueOccurrenceInfo]


# Type-specific details (only fields unique to each agent type)


class CriticRunSpecifics(BaseModel):
    agent_type: Literal[AgentType.CRITIC] = AgentType.CRITIC
    resolved_files: list[str] | None = Field(description="Resolved file paths for file_set examples")
    grader_runs: list[GraderRunInfo] = Field(description="Grader runs with their edges nested")
    reported_issues: list[ReportedIssueInfo] = Field(description="Issues found by the critic")


class GraderRunSpecifics(BaseModel):
    agent_type: Literal[AgentType.GRADER] = AgentType.GRADER
    grading_edges: list[GradingEdgeInfo] = Field(description="Output edges from this grader")


class OtherRunSpecifics(BaseModel):
    """Other agent types have no specific fields."""

    agent_type: Literal[AgentType.CRITIC_DEV_OPTIMIZE, AgentType.CRITIC_DEV_IMPROVE, AgentType.FREEFORM]


RunSpecifics = Annotated[CriticRunSpecifics | GraderRunSpecifics | OtherRunSpecifics, Field(discriminator="agent_type")]


class LLMCostStats(BaseModel):
    """LLM cost stats — used both per-model and as aggregate totals."""

    requests: int
    input_tokens: int
    cached_tokens: int
    output_tokens: int
    cost_usd: float

    @staticmethod
    def aggregate(by_model: dict[str, LLMCostStats]) -> LLMCostStats:
        return LLMCostStats(
            requests=sum(s.requests for s in by_model.values()),
            input_tokens=sum(s.input_tokens for s in by_model.values()),
            cached_tokens=sum(s.cached_tokens for s in by_model.values()),
            output_tokens=sum(s.output_tokens for s in by_model.values()),
            cost_usd=sum(s.cost_usd for s in by_model.values()),
        )


class LLMCostSummary(BaseModel):
    """Aggregated LLM cost summary for an agent run, with per-model breakdown."""

    totals: LLMCostStats
    by_model: dict[str, LLMCostStats]


class AgentRunDetail(BaseModel):
    """Detailed view of an agent run with type-specific details nested."""

    # Common fields for all agent types
    agent_run_id: UUID
    image_digest: str
    parent_agent_run_id: UUID | None
    model: str
    status: AgentRunStatus
    budget_usd: float
    container_exit_code: int | None
    created_at: datetime
    updated_at: datetime
    type_config: TypeConfig
    llm_call_count: int
    child_runs: list[ChildRunInfo]

    # LLM costs aggregated for this run
    llm_costs: LLMCostSummary | None

    # Type-specific details (discriminated union)
    details: RunSpecifics


class RunGradingSummary(BaseModel):
    """Grading summary for a critic run.

    Present for all critic runs that are in the recall_by_run view.
    Non-null even when no grading edges exist yet (drift_edges > 0, present_edges == 0).
    """

    present_edges: int = Field(description="Total grading edges created so far")
    drift_edges: int = Field(description="Pending grading edges not yet filled (from grading_pending)")
    tp_count: int = Field(description="Number of matched true positive edges (credit > 0)")
    fp_count: int = Field(description="Number of matched false positive edges (credit > 0)")
    total_credit: float = Field(description="Sum of credit across all grading edges")


class RunInfo(BaseModel):
    """Run information for list view."""

    agent_run_id: UUID
    image_digest: str
    type_config: TypeConfig
    model: str
    status: AgentRunStatus
    container_exit_code: int | None = None
    created_at: datetime
    updated_at: datetime
    split: Split | None = None
    reported_issues_count: int | None = None
    grading: RunGradingSummary | None = None
    llm_requests_count: int | None = None


class RunsListResponse(BaseModel):
    """Response for paginated runs list."""

    runs: list[RunInfo]
    total_count: int
    offset: int
    limit: int


class LLMRequestInfo(BaseModel):
    """LLM request information for API response.

    Directly mirrors LLMRequest ORM model fields. When the upstream returned
    an error (4xx/5xx), the raw error JSON is in response_error_body.
    """

    model_config = {"from_attributes": True}

    id: int
    model: str
    api_shape: LLMApiShape = LLMApiShape.RESPONSES
    request_body: dict[str, Any]
    response_body: dict[str, Any] | None
    response_error_body: dict[str, Any] | None = None
    error: str | None
    latency_ms: int | None
    created_at: datetime

    @model_validator(mode="before")
    @classmethod
    def _split_error_response_body(cls, data: Any) -> Any:
        """Move error response bodies to response_error_body."""
        if isinstance(data, LLMRequest):
            response_body = data.response_body
            if isinstance(response_body, dict) and "id" not in response_body:
                return {
                    "id": data.id,
                    "model": data.model,
                    "api_shape": data.api_shape,
                    "request_body": data.request_body,
                    "response_body": None,
                    "response_error_body": response_body,
                    "error": data.error,
                    "latency_ms": data.latency_ms,
                    "created_at": data.created_at,
                }
        elif isinstance(data, dict):
            response_body = data.get("response_body")
            if isinstance(response_body, dict) and "id" not in response_body:
                data = dict(data)
                data["response_error_body"] = data["response_body"]
                data["response_body"] = None
        return data


class LLMRequestsResponse(BaseModel):
    requests: list[LLMRequestInfo]


def edges_to_info(edges: list[GradingEdge]) -> list[GradingEdgeInfo]:
    """Convert GradingEdge ORM objects to API info objects."""
    return [
        GradingEdgeInfo(critique_issue_id=edge.critique_issue_id, target=edge.to_target(), rationale=edge.rationale)
        for edge in edges
    ]


@router.get("/active")
def list_active_runs(caller_db: CallerDb) -> ActiveRunsResponse:
    """List all active agent runs.

    Queries database for runs with IN_PROGRESS status.
    RLS policies filter visible runs based on caller's database role.
    """
    with caller_db.session() as session:
        db_runs = (
            session.query(AgentRun)
            .filter(AgentRun.status == AgentRunStatus.IN_PROGRESS)
            .order_by(AgentRun.created_at.desc())
            .all()
        )

        result = [ActiveRunInfo.model_validate(db_run, from_attributes=True) for db_run in db_runs]

    return ActiveRunsResponse(runs=result)


@router.get("")
def list_runs(
    caller_db: CallerDb,
    status: AgentRunStatus | None = None,
    image_digest: str | None = None,
    agent_type: AgentType | None = None,
    split: Split | None = None,
    example_kind: ExampleKind | None = None,
    offset: int = 0,
    limit: int = 100,
    sort_by: RunSortKey = RunSortKey.CREATED_AT,
    sort_dir: RunSortDirection = RunSortDirection.DESC,
) -> RunsListResponse:
    """List all agent runs with optional filters and pagination.

    RLS policies filter visible runs based on caller's database role.
    """
    limit = min(limit, 500)  # Cap at 500

    with caller_db.session() as session:
        query = session.query(AgentRun)

        if status:
            query = query.filter(AgentRun.status == status)
        if image_digest:
            query = query.filter(AgentRun.image_digest == image_digest)
        if agent_type:
            # agent_type is stored in JSONB type_config
            query = query.filter(AgentRun.type_config["agent_type"].astext == agent_type)
        if example_kind:
            # example_kind is at type_config->'example'->>'kind'
            query = query.filter(AgentRun.type_config["example"]["kind"].astext == example_kind)

        # Join with snapshots to get split.
        # Critic runs: type_config->'example'->>'snapshot_slug'
        # Grader runs: type_config->>'snapshot_slug'
        snapshot_slug_expr = func.coalesce(
            AgentRun.type_config["example"]["snapshot_slug"].astext, AgentRun.type_config["snapshot_slug"].astext
        )
        query = query.outerjoin(Snapshot, snapshot_slug_expr == Snapshot.slug)

        if split:
            query = query.filter(Snapshot.split == split)

        total_count = query.count()

        # Subquery: count reported issues per critic run
        issues_subq = (
            session.query(ReportedIssue.agent_run_id, func.count().label("issues_count"))
            .group_by(ReportedIssue.agent_run_id)
            .subquery()
        )

        # Subquery: grading summary per critic run (aggregated from grading edges)
        grading_subq = (
            session.query(
                GradingEdge.critique_run_id,
                func.count().label("total_edges"),
                func.count(case((GradingEdge.tp_id.isnot(None) & (GradingEdge.credit > 0), 1))).label("tp_count"),
                func.count(case((GradingEdge.fp_id.isnot(None) & (GradingEdge.credit > 0), 1))).label("fp_count"),
                func.coalesce(func.sum(GradingEdge.credit), 0.0).label("total_credit"),
            )
            .group_by(GradingEdge.critique_run_id)
            .subquery()
        )

        # Subquery: count LLM requests per run
        llm_requests_subq = (
            session.query(LLMRequest.agent_run_id, func.count().label("llm_requests_count"))
            .group_by(LLMRequest.agent_run_id)
            .subquery()
        )

        runs_query = (
            query.add_columns(
                Snapshot.split,
                issues_subq.c.issues_count,
                grading_subq.c.total_edges,
                grading_subq.c.tp_count,
                grading_subq.c.fp_count,
                grading_subq.c.total_credit,
                llm_requests_subq.c.llm_requests_count,
                RecallByRun.missing_grading_edges,
            )
            .outerjoin(issues_subq, AgentRun.agent_run_id == issues_subq.c.agent_run_id)
            .outerjoin(grading_subq, AgentRun.agent_run_id == grading_subq.c.critique_run_id)
            .outerjoin(llm_requests_subq, AgentRun.agent_run_id == llm_requests_subq.c.agent_run_id)
            .outerjoin(RecallByRun, AgentRun.agent_run_id == RecallByRun.critic_run_id)
        )

        # These are the only sortable list columns. Display-only aggregates stay
        # unsortable until they have explicit SQL ordering semantics.
        sort_column = {
            RunSortKey.AGENT_RUN_ID: AgentRun.agent_run_id,
            RunSortKey.IMAGE_DIGEST: AgentRun.image_digest,
            RunSortKey.SPLIT: cast(Snapshot.split, String),
            RunSortKey.MODEL: AgentRun.model,
            RunSortKey.STATUS: cast(AgentRun.status, String),
            RunSortKey.CREATED_AT: AgentRun.created_at,
        }[sort_by]
        if sort_by is RunSortKey.SPLIT:
            # Missing splits sort first ascending and last descending.
            primary_order = (
                sort_column.asc().nullsfirst() if sort_dir is RunSortDirection.ASC else sort_column.desc().nullslast()
            )
        else:
            primary_order = sort_column.asc() if sort_dir is RunSortDirection.ASC else sort_column.desc()

        runs_query = runs_query.order_by(primary_order)
        if sort_by is not RunSortKey.AGENT_RUN_ID:
            runs_query = runs_query.order_by(AgentRun.agent_run_id.asc())

        runs_with_extras = runs_query.offset(offset).limit(limit).all()

        return RunsListResponse(
            runs=[
                _build_run_info(
                    r,
                    split=split,
                    reported_issues_count=issues_count,
                    grading=_build_grading_summary(
                        total_edges=total_edges,
                        tp_count=tp_count,
                        fp_count=fp_count,
                        total_credit=total_credit,
                        missing_grading_edges=missing_grading_edges,
                    ),
                    llm_requests_count=llm_requests_count,
                )
                for r, split, issues_count, total_edges, tp_count, fp_count, total_credit, llm_requests_count, missing_grading_edges in runs_with_extras
            ],
            total_count=total_count,
            offset=offset,
            limit=limit,
        )


@router.get("/{run_id}")
def get_run(run_id: UUID, caller_db: CallerDb) -> AgentRunDetail:
    """Get details of a specific agent run. RLS enforces access."""
    with caller_db.session() as session:
        run = session.get(AgentRun, run_id)
        if run is None:
            raise HTTPException(status_code=404, detail=f"Agent run {run_id} not found")

        # Count LLM API calls for this run
        llm_call_count = session.query(LLMRequest).filter(LLMRequest.agent_run_id == run_id).count()

        # Get child runs
        child_run_rows = (
            session.query(AgentRun).filter(AgentRun.parent_agent_run_id == run_id).order_by(AgentRun.created_at).all()
        )
        child_runs = [
            ChildRunInfo(agent_run_id=child.agent_run_id, agent_type=child.type_config.agent_type, status=child.status)
            for child in child_run_rows
        ]

        # Resolve files for critic runs with file_set examples
        resolved_files: list[str] | None = None
        grader_runs: list[GraderRunInfo] = []
        reported_issues: list[ReportedIssueInfo] = []
        grading_edges_for_grader: list[GradingEdgeInfo] = []

        if run.type_config.agent_type == AgentType.CRITIC:
            example = run.type_config.example
            if example.kind == ExampleKind.FILE_SET:
                members = (
                    session.query(FileSetMember.file_path)
                    .filter(
                        FileSetMember.snapshot_slug == example.snapshot_slug,
                        FileSetMember.files_hash == example.files_hash,
                    )
                    .order_by(FileSetMember.file_path)
                    .all()
                )
                resolved_files = [m.file_path for m in members]

            # Find grader runs for this snapshot
            grader_rows = (
                session.query(AgentRun)
                .filter(
                    AgentRun.type_config["agent_type"].astext == AgentType.GRADER,
                    AgentRun.type_config["snapshot_slug"].astext == example.snapshot_slug,
                )
                .order_by(AgentRun.created_at)
                .all()
            )

            # Fetch all edges for this critic run from all graders
            grader_run_ids = [g.agent_run_id for g in grader_rows]
            all_edges = (
                session.query(GradingEdge)
                .filter(GradingEdge.grader_run_id.in_(grader_run_ids), GradingEdge.critique_run_id == run_id)
                .all()
                if grader_run_ids
                else []
            )
            edges_by_grader: defaultdict[UUID, list[GradingEdge]] = defaultdict(list)
            for edge in all_edges:
                edges_by_grader[edge.grader_run_id].append(edge)

            # Build GraderRunInfo with pre-grouped edges (only include graders with edges for this run)
            for grader in grader_rows:
                grader_edges = edges_by_grader.get(grader.agent_run_id, [])
                if grader_edges:  # Only include if there are edges for this critic run
                    grader_runs.append(
                        GraderRunInfo(
                            agent_run_id=grader.agent_run_id,
                            status=grader.status,
                            grading_edges=edges_to_info(grader_edges),
                        )
                    )

            # Get reported issues for critic runs
            reported_issues = [
                ReportedIssueInfo(
                    issue_id=issue.issue_id,
                    rationale=issue.rationale,
                    occurrences=[
                        ReportedIssueOccurrenceInfo(occurrence_id=occ.id, note=None, locations=occ.locations)
                        for occ in issue.occurrences
                    ],
                )
                for issue in run.reported_issues
            ]

        elif run.type_config.agent_type == AgentType.GRADER:
            # For grader runs, get their own edges
            edges = session.query(GradingEdge).filter(GradingEdge.grader_run_id == run_id).all()
            grading_edges_for_grader = edges_to_info(edges)

        # Build type-specific details
        details: CriticRunSpecifics | GraderRunSpecifics | OtherRunSpecifics
        if run.type_config.agent_type == AgentType.CRITIC:
            details = CriticRunSpecifics(
                resolved_files=resolved_files, grader_runs=grader_runs, reported_issues=reported_issues
            )
        elif run.type_config.agent_type == AgentType.GRADER:
            details = GraderRunSpecifics(grading_edges=grading_edges_for_grader)
        else:
            details = OtherRunSpecifics(agent_type=run.type_config.agent_type)

        # Get LLM cost stats for this run
        llm_cost_rows = session.query(LLMRunCost).filter(LLMRunCost.agent_run_id == run_id).all()

        llm_costs: LLMCostSummary | None = None
        if llm_cost_rows:
            by_model: dict[str, LLMCostStats] = {
                row.model: LLMCostStats(
                    requests=row.request_count or 0,
                    input_tokens=row.input_tokens or 0,
                    cached_tokens=row.cached_input_tokens or 0,
                    output_tokens=row.output_tokens or 0,
                    cost_usd=row.cost_usd or 0.0,
                )
                for row in llm_cost_rows
            }
            llm_costs = LLMCostSummary(totals=LLMCostStats.aggregate(by_model), by_model=by_model)

        # Return unified AgentRunDetail with nested type-specific details
        return AgentRunDetail(
            agent_run_id=run.agent_run_id,
            image_digest=run.image_digest,
            parent_agent_run_id=run.parent_agent_run_id,
            model=run.model,
            status=run.status,
            budget_usd=run.budget_usd,
            container_exit_code=run.container_exit_code,
            created_at=run.created_at,
            updated_at=run.updated_at,
            type_config=run.type_config,
            llm_call_count=llm_call_count,
            child_runs=child_runs,
            llm_costs=llm_costs,
            details=details,
        )


@router.get("/{run_id}/llm_requests")
def get_run_llm_requests(run_id: UUID, caller_db: CallerDb) -> LLMRequestsResponse:
    """Get LLM requests for a specific agent run. RLS filters visible requests."""
    with caller_db.session() as session:
        run = session.get(AgentRun, run_id)
        if run is None:
            raise HTTPException(status_code=404, detail=f"Agent run {run_id} not found")

        requests = (
            session.query(LLMRequest)
            .filter(LLMRequest.agent_run_id == run_id)
            .order_by(LLMRequest.created_at.asc())
            .all()
        )

        return LLMRequestsResponse(requests=[LLMRequestInfo.model_validate(req) for req in requests])


class RunLogsResponse(BaseModel):
    run_id: UUID
    logs: str


@router.get("/{run_id}/logs")
async def get_run_logs(run_id: UUID, caller_db: CallerDb) -> RunLogsResponse:
    """Container logs for an agent run, fetched from Loki.

    RLS-scoped: an agent (e.g. critic_dev) sees only runs it launched (its
    descendants); admin/evaluator see all. Container logs are not persisted to
    the DB — only the run's status is — so this reads them back from Loki by the
    run's pod label. (The LLM transcript is read separately from /llm_requests.)
    """
    with caller_db.session() as session:
        run = session.get(AgentRun, run_id)
        if run is None:
            raise HTTPException(status_code=404, detail=f"Agent run {run_id} not found")
        start, end = run_log_window(
            created_at=run.created_at,
            last_status_change=run.updated_at,
            is_in_progress=run.status == AgentRunStatus.IN_PROGRESS,
            now=datetime.now(UTC),
        )
    return RunLogsResponse(run_id=run_id, logs=await fetch_run_logs(run_id, start=start, end=end))


def _build_grading_summary(
    *,
    total_edges: int | None = None,
    tp_count: int | None = None,
    fp_count: int | None = None,
    total_credit: float | None = None,
    missing_grading_edges: int | None = None,
) -> RunGradingSummary | None:
    if missing_grading_edges is not None:
        return RunGradingSummary(
            present_edges=total_edges or 0,
            drift_edges=missing_grading_edges,
            tp_count=tp_count or 0,
            fp_count=fp_count or 0,
            total_credit=total_credit or 0.0,
        )
    return None


def _build_run_info(
    run: AgentRun,
    *,
    split: Split | None,
    reported_issues_count: int | None,
    grading: RunGradingSummary | None,
    llm_requests_count: int | None,
) -> RunInfo:
    """Convert an AgentRun ORM object and its aggregate data to RunInfo."""
    return RunInfo(
        agent_run_id=run.agent_run_id,
        image_digest=run.image_digest,
        type_config=run.type_config,
        model=run.model,
        status=run.status,
        container_exit_code=run.container_exit_code,
        created_at=run.created_at,
        updated_at=run.updated_at,
        split=split,
        reported_issues_count=reported_issues_count,
        grading=grading,
        llm_requests_count=llm_requests_count,
    )
