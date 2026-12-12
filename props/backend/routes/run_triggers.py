"""Endpoints that launch agent runs (validation batches, optimize, improve, critic) and track validation jobs."""

from __future__ import annotations

import asyncio
import logging
import random
from collections import defaultdict
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Annotated
from uuid import UUID, uuid4

from fastapi import APIRouter, Depends, HTTPException, Request
from pydantic import BaseModel, Field

from props.backend.auth import (
    AgentRole,
    AuthenticatedIdentity,
    RequestIdentity,
    require_critic_run_access,
    require_evaluator_or_admin_access,
)
from props.backend.deps import AdminDb
from props.backend.routes.ground_truth import get_snapshot_or_404
from props.core.agent_types import AgentType, TargetMetric
from props.core.eval_api_models import RunCriticRequest, StartCriticResponse
from props.core.models.examples import ExampleKind, ExampleSpec
from props.core.oci_utils import BUILTIN_TAG
from props.core.splits import Split
from props.db.database import Database
from props.db.examples import Example
from props.db.models import AgentRun, AgentRunStatus, GradingEdge, RecallByDefinitionSplitKind, Snapshot
from props.db.query_builders import query_recall_by_example
from props.orchestration.agent_registry import AgentRegistry
from props.orchestration.agent_run import BudgetExceededError, ImageResolutionError

router = APIRouter()
logger = logging.getLogger(__name__)


class JobStatus(StrEnum):
    """Validation job status."""

    RUNNING = "running"
    COMPLETED = "completed"
    FAILED = "failed"


class ValidationRunRequest(BaseModel):
    image_digest: str
    example_kind: ExampleKind
    split: Split = Split.VALID
    n_samples: int = Field(ge=1, le=50, default=5)
    critic_model: str
    budget_usd: float = Field(ge=0, description="Max USD cost per critic agent")


class ValidationRunResponse(BaseModel):
    job_id: UUID
    status: JobStatus
    n_examples_sampled: int
    message: str


class JobInfo(BaseModel):
    """Information about a validation job."""

    job_id: UUID
    image_digest: str
    example_kind: ExampleKind
    n_samples: int
    status: JobStatus
    completed: int
    failed: int


class JobsResponse(BaseModel):
    jobs: list[JobInfo]


@dataclass
class ValidationJob:
    """Tracks a validation batch job."""

    job_id: UUID
    image_digest: str
    example_kind: ExampleKind
    n_samples: int
    critic_model: str
    budget_usd: float
    status: JobStatus = JobStatus.RUNNING
    completed: int = 0
    failed: int = 0
    task: asyncio.Task | None = None
    examples: list[ExampleSpec] = field(default_factory=list)


# In-memory job tracking (jobs are transient, not persisted)
_jobs: dict[UUID, ValidationJob] = {}


def get_registry(request: Request) -> AgentRegistry:
    """Get registry from app state."""
    registry = request.app.state.registry
    if registry is None:
        raise HTTPException(
            status_code=503, detail="Agent registry is still initializing; retry after /readyz returns 200."
        )
    return registry  # type: ignore[no-any-return]


Registry = Annotated[AgentRegistry, Depends(get_registry)]


@router.get("/jobs", dependencies=[Depends(require_evaluator_or_admin_access)])
def list_jobs() -> JobsResponse:
    """List all validation jobs."""
    return JobsResponse(jobs=_get_active_jobs())


@router.post("/validation", dependencies=[Depends(require_evaluator_or_admin_access)])
async def trigger_validation_runs(
    body: ValidationRunRequest, admin_db: AdminDb, registry: Registry
) -> ValidationRunResponse:
    """Trigger validation critic runs: sample N examples, run 1 critic per example.

    Runs are started in the background in parallel. Poll /api/runs/jobs for status.
    Grading is handled automatically by snapshot graders.
    """
    # Get examples of the requested kind and split
    with admin_db.session() as session:
        examples = (
            session.query(Example)
            .join(Snapshot, Snapshot.slug == Example.snapshot_slug)
            .filter(Snapshot.split == body.split)
            .filter(Example.example_kind == body.example_kind)
            .order_by(Example.snapshot_slug)
            .all()
        )

        if not examples:
            raise HTTPException(status_code=404, detail=f"No {body.split} examples of kind {body.example_kind}")

        # Sample N examples
        n_to_sample = min(body.n_samples, len(examples))
        sampled = random.sample(examples, n_to_sample)
        example_specs = [e.to_example_spec() for e in sampled]

    # Create job
    job_id = uuid4()
    job = ValidationJob(
        job_id=job_id,
        image_digest=body.image_digest,
        example_kind=body.example_kind,
        n_samples=n_to_sample,
        critic_model=body.critic_model,
        budget_usd=body.budget_usd,
        examples=example_specs,
    )
    _jobs[job_id] = job

    # Spawn background task with parallel execution
    job.task = asyncio.create_task(_run_validation_batch(job=job, registry=registry, db=admin_db))

    slugs = [e.snapshot_slug for e in example_specs[:3]]
    message = f"Started {n_to_sample} validation runs. Snapshots: {slugs}{'...' if n_to_sample > 3 else ''}"

    return ValidationRunResponse(
        job_id=job_id, status=JobStatus.RUNNING, n_examples_sampled=n_to_sample, message=message
    )


async def _run_validation_batch(job: ValidationJob, registry: AgentRegistry, db: Database) -> None:
    """Run critic for each example in the job, in parallel.

    Grading is handled automatically by snapshot graders.
    """
    # Default timeout: 1 hour per agent
    timeout_seconds = 3600

    try:
        image = await registry.resolve_image(AgentType.CRITIC, job.image_digest)

        async def run_one(example: ExampleSpec) -> bool:
            """Run critic for one example. Returns True on success."""
            try:
                logger.info(f"[Job {job.job_id}] Running critic on {example.snapshot_slug}")
                critic_run_id = await registry.run_critic(
                    image=image,
                    example=example,
                    model=job.critic_model,
                    wait_for_exit=True,
                    timeout_seconds=timeout_seconds,
                    parent_run_id=None,
                    budget_usd=job.budget_usd,
                )

                # Check critic status
                with db.session() as session:
                    critic_run = session.get(AgentRun, critic_run_id)
                    if (
                        critic_run is None
                        or critic_run.status != AgentRunStatus.EXITED
                        or critic_run.container_exit_code != 0
                    ):
                        status = critic_run.status if critic_run else "not found"
                        logger.warning(f"[Job {job.job_id}] Critic failed with status {status}")
                        return False

                logger.info(f"[Job {job.job_id}] Critic exited: {critic_run_id}")
                return True

            except Exception:
                logger.exception(f"[Job {job.job_id}] Error processing {example.snapshot_slug}")
                return False

        # Run all examples in parallel
        results = await asyncio.gather(*[run_one(e) for e in job.examples], return_exceptions=True)

        # Count successes and failures
        for result in results:
            if result is True:
                job.completed += 1
            else:
                job.failed += 1

        job.status = JobStatus.COMPLETED
        logger.info(f"[Job {job.job_id}] Finished: {job.completed} completed, {job.failed} failed")

    except Exception:
        logger.exception(f"[Job {job.job_id}] Batch failed")
        job.status = JobStatus.FAILED


class OptimizeRunRequest(BaseModel):
    target_metric: TargetMetric = Field(description="Validation metric mode: whole-repo or targeted")
    budget_usd: float = Field(ge=0, description="Dollar budget for optimization")
    optimizer_model: str = Field(description="Model for the optimizer agent")
    critic_model: str = Field(description="Model for critic evaluations")
    timeout_seconds: int = Field(ge=60, le=86400, description="Container timeout in seconds")


class OptimizeRunResponse(BaseModel):
    agent_run_id: UUID


@router.post("/optimize", dependencies=[Depends(require_evaluator_or_admin_access)])
async def trigger_optimize_run(body: OptimizeRunRequest, registry: Registry) -> OptimizeRunResponse:
    """Launch a critic developer optimize agent."""
    image = await registry.resolve_image(AgentType.CRITIC_DEV_OPTIMIZE, BUILTIN_TAG)
    run_id = await registry.run_critic_dev_optimize(
        image=image,
        budget_usd=body.budget_usd,
        optimizer_model=body.optimizer_model,
        critic_model=body.critic_model,
        target_metric=body.target_metric,
        wait_for_exit=False,
        timeout_seconds=body.timeout_seconds,
    )
    return OptimizeRunResponse(agent_run_id=run_id)


class ImproveRunRequest(BaseModel):
    n_examples: int = Field(default=10, ge=1, le=100, description="Number of Pareto-optimal training examples")
    budget_usd: float = Field(ge=0, description="Dollar budget for improvement")
    improvement_model: str = Field(description="Model for the improvement agent")
    critic_model: str = Field(description="Model for critic evaluations")
    timeout_seconds: int = Field(ge=60, le=86400, description="Container timeout in seconds")
    baseline_image_digests: list[str] | None = Field(
        default=None, description="Baseline definitions to improve. If None, auto-selects best by validation LCB."
    )
    examples: list[ExampleSpec] | None = Field(
        default=None, description="Training examples. If None, auto-selects Pareto-optimal from best definition."
    )


class ImproveRunResponse(BaseModel):
    agent_run_id: UUID
    definition_id: str = Field(description="Selected definition (provided or auto-selected)")
    n_examples_selected: int


@router.post("/improve", dependencies=[Depends(require_evaluator_or_admin_access)])
async def trigger_improve_run(body: ImproveRunRequest, admin_db: AdminDb, registry: Registry) -> ImproveRunResponse:
    """Launch a critic developer improve agent.

    When baseline_image_digests and examples are provided, uses them directly.
    Otherwise, auto-selects the best critic definition (by validation LCB) and
    top Pareto training examples.
    """
    if body.baseline_image_digests and body.examples:
        # Use provided values directly
        definition_id = body.baseline_image_digests[0]
        allowed_examples = body.examples
    else:
        # Auto-select definition and examples
        with admin_db.session() as session:
            # Find definitions with enough graded training examples
            critic_runs = (
                session.query(AgentRun)
                .filter(
                    AgentRun.type_config["agent_type"].astext == AgentType.CRITIC,
                    AgentRun.status == AgentRunStatus.EXITED,
                )
                .all()
            )

            definition_to_examples: defaultdict[str, set[ExampleSpec]] = defaultdict(set)
            for cr in critic_runs:
                critic_config = cr.critic_config()
                example_spec = critic_config.example
                snapshot = session.query(Snapshot).filter_by(slug=example_spec.snapshot_slug).first()
                if not snapshot or snapshot.split != Split.TRAIN:
                    continue
                # Check if this critic run has been graded (has grading edges)
                has_grading = session.query(GradingEdge).filter(GradingEdge.critique_run_id == cr.agent_run_id).first()
                if has_grading:
                    definition_to_examples[cr.image_digest].add(example_spec)

            eligible = [
                (def_id, len(examples))
                for def_id, examples in definition_to_examples.items()
                if len(examples) >= body.n_examples
            ]
            if not eligible:
                raise HTTPException(
                    status_code=422, detail=f"No definitions have {body.n_examples}+ training examples with grader runs"
                )

            eligible_ids = {d for d, _ in eligible}

            # Pick best by validation LCB (whole-snapshot)
            valid_stats = (
                session.query(RecallByDefinitionSplitKind)
                .filter(
                    RecallByDefinitionSplitKind.split == Split.VALID,
                    RecallByDefinitionSplitKind.example_kind == ExampleKind.WHOLE_SNAPSHOT,
                    RecallByDefinitionSplitKind.critic_image_digest.in_(eligible_ids),
                )
                .all()
            )
            with_runs = [
                s for s in valid_stats if s.status_counts and s.status_counts.get(AgentRunStatus.EXITED, 0) > 0
            ]
            if not with_runs:
                raise HTTPException(
                    status_code=422,
                    detail=f"No definitions with {body.n_examples}+ training examples have validation results",
                )

            def get_lcb(s: RecallByDefinitionSplitKind) -> float:
                return s.recall_stats.lcb95 if s.recall_stats and s.recall_stats.lcb95 is not None else -1.0

            best = max(with_runs, key=get_lcb)
            definition_id = best.critic_image_digest

            # TODO: Definition and example selection is currently automatic (best LCB95
            # definition, top-N examples by recall). Eventually expose this via a frontend
            # affordance so the user can choose which definition to improve and which
            # examples to focus on.

            # Select Pareto-optimal training examples
            recall_rows = query_recall_by_example(session, split=Split.TRAIN, critic_image_digest=definition_id)
            if not recall_rows:
                raise HTTPException(status_code=422, detail=f"No grader runs found for definition {definition_id[:16]}")

            sorted_examples = sorted(
                [(row.example, row.recall) for row in recall_rows], key=lambda x: x[1], reverse=True
            )
            allowed_examples = [ex for ex, _ in sorted_examples[: body.n_examples]]

    image = await registry.resolve_image(AgentType.CRITIC_DEV_IMPROVE, BUILTIN_TAG)
    run_id = await registry.run_critic_dev_improve(
        image=image,
        examples=allowed_examples,
        baseline_image_digests=body.baseline_image_digests or [definition_id],
        budget_usd=body.budget_usd,
        improvement_model=body.improvement_model,
        critic_model=body.critic_model,
        wait_for_exit=False,
        timeout_seconds=body.timeout_seconds,
    )

    return ImproveRunResponse(
        agent_run_id=run_id, definition_id=definition_id, n_examples_selected=len(allowed_examples)
    )


@router.post("/critic")
async def start_critic(
    body: RunCriticRequest,
    admin_db: AdminDb,
    auth: Annotated[RequestIdentity, Depends(require_critic_run_access)],
    registry: Registry,
) -> StartCriticResponse:
    """Start a critic agent using an agent package. Returns immediately with critic_run_id.

    Uses admin_db: this is a privileged API that starts container workloads.

    Validates split-based access restrictions:
    - TRAIN split: all example types allowed
    - VALID split: restrictions depend on target_metric mode
    - TEST split: completely off-limits

    The critic runs asynchronously. Poll GET /api/runs/{critic_run_id} for status, then
    use wait_until_graded() once the run exits.
    """
    parent_run_id = (
        auth.role.agent_run_id if isinstance(auth, AuthenticatedIdentity) and isinstance(auth.role, AgentRole) else None
    )
    # Validate snapshot and example
    with admin_db.session() as session:
        snapshot_slug = body.example.snapshot_slug
        db_snapshot = get_snapshot_or_404(session, snapshot_slug)

        if db_snapshot.split == Split.TEST:
            raise HTTPException(
                status_code=403,
                detail=f"Access denied: test split is off-limits. Snapshot {snapshot_slug} is in test split.",
            )

        example = Example.from_spec_or_none(session, body.example)
        if not example:
            raise HTTPException(status_code=404, detail=f"Example not found: {body.example.model_dump()}")

    # Resolve image ref
    try:
        image = await registry.resolve_image(AgentType.CRITIC, body.definition_id)
    except ImageResolutionError as e:
        raise HTTPException(status_code=422, detail=str(e))

    # Start critic in the background — returns immediately
    try:
        critic_run_id = await registry.run_critic(
            image=image,
            example=body.example,
            model=body.critic_model,
            wait_for_exit=False,
            timeout_seconds=body.timeout_seconds,
            parent_run_id=parent_run_id,
            budget_usd=body.budget_usd,
        )
    except BudgetExceededError as e:
        raise HTTPException(status_code=422, detail=str(e))

    return StartCriticResponse(critic_run_id=critic_run_id)


def _get_active_jobs() -> list[JobInfo]:
    """Get active validation jobs from in-memory store."""
    return [JobInfo.model_validate(job, from_attributes=True) for job in _jobs.values()]
