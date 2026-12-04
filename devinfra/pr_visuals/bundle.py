"""Build and upload immutable visual-review bundles."""

from __future__ import annotations

import hashlib
import json
import logging
import mimetypes
import re
import shutil
import subprocess
import tempfile
from collections import defaultdict
from collections.abc import Iterable
from io import BytesIO
from pathlib import Path
from typing import TYPE_CHECKING, Literal

from devinfra.pr_visuals.artifacts import Download, Runner
from devinfra.pr_visuals.baseline import BaselineSource, ResolvedBaseline, resolve_baseline
from devinfra.pr_visuals.collected import CollectedAsset, CollectedVariant, CollectedVisualTest, ImageMaterialization
from devinfra.pr_visuals.collection import CollectionIssue, OutputObservation, ResultKey, collect_outputs
from devinfra.pr_visuals.gallery import review_test_page_data, templates
from devinfra.pr_visuals.image_storage import ImageSource, download_all, publish_shared_images, read_verified_png
from devinfra.pr_visuals.metadata import (
    REVIEW_PREFIX,
    ReviewAsset,
    ReviewBundleMetadata,
    ReviewIssue,
    ReviewIssueSource,
    ReviewResult,
    ReviewTest,
    ReviewVariant,
    shared_image_key,
)
from devinfra.pr_visuals.render_common import test_impact_key
from devinfra.pr_visuals.visual_diff import compare_pngs

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

logger = logging.getLogger(__name__)

FULL_SHA = re.compile(r"^[0-9a-f]{40}$")


def _group_result_messages(results: Iterable[tuple[ResultKey, str]]) -> list[ReviewIssue]:
    groups: dict[tuple[str, str | None, int | None, int | None, str], set[int | None]] = defaultdict(set)
    for result, message in results:
        groups[result.invocation, result.configuration, result.run, result.attempt, message].add(result.shard)
    return [
        ReviewIssue(
            message=message,
            source=ReviewIssueSource(
                invocation=invocation,
                configuration=configuration,
                run=run,
                attempt=attempt,
                shards=sorted(shards, key=lambda shard: (shard is None, shard or 0)),
            ),
        )
        for (invocation, configuration, run, attempt, message), shards in groups.items()
    ]


def _collection_issue_message(issue: CollectionIssue) -> str:
    details: list[str] = []
    if issue.output is not None:
        checkpoint = "<default>" if issue.output.checkpoint is None else issue.output.checkpoint
        details.extend((f"case {issue.output.case_id!r}", f"checkpoint {checkpoint!r}", f"role {issue.output.role!r}"))
    if issue.record is not None:
        details.append(f"record {issue.record!r}")
    return issue.message if not details else f"{issue.message}: {', '.join(details)}"


def _group_collection_issues(issues: Iterable[CollectionIssue]) -> list[ReviewIssue]:
    def result_messages() -> Iterable[tuple[ResultKey, str]]:
        for issue in issues:
            if issue.result is None:
                raise ValueError("per-result collection issue has no result provenance")
            message = _collection_issue_message(issue)
            yield from ((result, message) for result in (issue.result, *issue.related_results))

    return _group_result_messages(result_messages())


def target_slug(label: str, *, repository: str) -> str:
    readable = re.sub(r"[^a-z0-9]+", "-", label.lower()).strip("-")
    if not readable:
        raise ValueError(f"cannot create URL slug for Bazel target {label!r}")
    digest = hashlib.sha256(json.dumps([repository, label], separators=(",", ":")).encode()).hexdigest()[:16]
    return f"{readable[:80]}-{digest}"


def collect_visual_tests(
    invocations: list[str],
    destination: Path,
    *,
    repository: str,
    bbapi: Path = Path("bbapi"),
    run: Runner = subprocess.run,
) -> list[CollectedVisualTest]:
    """Collect screenshot variants selected from exact test results by the collector."""
    collected = collect_outputs(invocations, repository, bbapi=bbapi, run=run)
    by_target: dict[str, list[OutputObservation]] = defaultdict(list)
    for observation in collected.selected:
        if observation.key.role == "screenshot":
            by_target[observation.key.target].append(observation)
    # A failed attempt can be the only evidence that this target produces screenshots.
    # Expose an incomplete target rather than silently reporting no visual outputs.
    for observation in collected.observations:
        if observation.key.role == "screenshot":
            by_target.setdefault(observation.key.target, [])
    for result in collected.results:
        if result.record_count and (result.issues or result.retried_by is not None):
            by_target.setdefault(result.result.target, [])
    tests: list[CollectedVisualTest] = []
    for target, selected in sorted(by_target.items()):
        target_results = [entry for entry in collected.results if entry.result.target == target]
        issues = _group_collection_issues(issue for entry in target_results for issue in entry.issues)
        if any(entry.overall_status not in ("PASSED", "FLAKY") for entry in target_results):
            issues.append(ReviewIssue(message="The overall test result did not complete successfully."))
        notices = _group_result_messages(
            (entry.result, f"superseded by attempt {entry.retried_by}")
            for entry in target_results
            if entry.retried_by is not None
        )
        configurations = {entry.result.configuration for entry in target_results}
        configuration = next(iter(configurations)) if len(configurations) == 1 else None
        if len(configurations) != 1 or None in configurations:
            issues.append(
                ReviewIssue(message="Multiple or unknown Bazel configurations prevent a coherent comparison.")
            )
        run_rosters: dict[tuple[str, str | None, int | None], set[tuple[str, str | None, str]]] = {}
        for result in target_results:
            if result.selected:
                run_key = (result.result.invocation, result.result.configuration, result.result.run)
                run_rosters.setdefault(run_key, set())
        grouped: dict[tuple[str, str | None, str], list[OutputObservation]] = defaultdict(list)
        for observation in selected:
            identity = (observation.key.case_id, observation.key.checkpoint, observation.key.role)
            grouped[identity].append(observation)
            run_rosters[(observation.result.invocation, observation.result.configuration, observation.result.run)].add(
                identity
            )
        if len({frozenset(roster) for roster in run_rosters.values()}) > 1:
            issues.append(ReviewIssue(message="Successful runs or invocations published different screenshot rosters."))
        titles = {item.title for item in selected if item.title}
        if len(titles) > 1:
            issues.append(ReviewIssue(message="Screenshot records disagree on the target title."))
        title = min(titles) if titles else target
        assets: list[CollectedAsset] = []
        for (case_id, checkpoint, role), observations in sorted(grouped.items(), key=lambda pair: repr(pair[0])):
            labels = {item.label for item in observations if item.label}
            if len(labels) > 1:
                issues.append(ReviewIssue(message=f"{case_id}: screenshot records disagree on the display label."))
            label = min(labels) if labels else case_id + (f" — {checkpoint}" if checkpoint else "")
            variants_by_digest: dict[str, list[OutputObservation]] = defaultdict(list)
            for item in observations:
                if item.digest is None:
                    issues.append(ReviewIssue(message=f"{case_id}: the screenshot has no verified CAS digest."))
                    continue
                variants_by_digest[item.digest].append(item)
            variants: list[CollectedVariant] = []
            for digest, items in sorted(variants_by_digest.items()):
                item = items[0]
                image_path = destination / target_slug(target, repository=repository) / f"{digest}.png"
                variants.append(
                    CollectedVariant(
                        image_path,
                        digest,
                        [
                            ReviewResult(
                                invocation=source.result.invocation,
                                configuration=source.result.configuration,
                                run=source.result.run,
                                shard=source.result.shard,
                                attempt=source.result.attempt,
                                status=source.status,
                                uri=source.uri,
                                record_uri=source.record_uri,
                            )
                            for source in items
                        ],
                        item.size,
                    )
                )
            if variants:
                assets.append(CollectedAsset(case_id, checkpoint, role, label, variants))
        tests.append(
            CollectedVisualTest(
                target, target_slug(target, repository=repository), title, assets, configuration, issues, notices
            )
        )
    return tests


def _comparable_baseline(test: CollectedVisualTest, baseline: ResolvedBaseline | None) -> bool:
    return bool(
        baseline is not None
        and baseline.metadata.comparison_profile == "bazel-configuration-exact-v1"
        and test.configuration
        and baseline.metadata.configuration == test.configuration
    )


def _requires_pixel_comparison(asset: CollectedAsset, baseline_asset: ReviewAsset | None) -> bool:
    return bool(
        baseline_asset is not None
        and len(asset.variants) == 1
        and baseline_asset.candidate_sha256 != asset.variants[0].sha256
    )


def required_candidate_pixels(
    tests: list[CollectedVisualTest], baselines: dict[str, ResolvedBaseline | None] | None
) -> set[str]:
    """Select candidate bytes used by the same comparison branch as classification."""
    required: set[str] = set()
    if baselines is None:
        return required
    for test in tests:
        baseline = baselines[test.slug]
        if not _comparable_baseline(test, baseline):
            continue
        assert baseline is not None
        baseline_by_identity = {_asset_identity(asset): asset for asset in baseline.metadata.assets}
        if len(baseline_by_identity) != len(baseline.metadata.assets):
            raise ValueError(f"{test.target_label}: duplicate identities in baseline metadata")
        for asset in test.assets:
            if _requires_pixel_comparison(asset, baseline_by_identity.get(_asset_identity(asset))):
                required.add(asset.variants[0].sha256)
    return required


def materialize_visual_tests(
    tests: list[CollectedVisualTest],
    *,
    required_pixel_digests: set[str],
    bbapi: Path = Path("bbapi"),
    run: Runner = subprocess.run,
) -> ImageMaterialization:
    """Stage required candidate pixels; leave other CAS blobs for the image barrier."""
    variants_by_digest: dict[str, list[CollectedVariant]] = defaultdict(list)
    for test in tests:
        for asset in test.assets:
            for variant in asset.variants:
                variants_by_digest[variant.sha256].append(variant)

    unknown = required_pixel_digests - variants_by_digest.keys()
    if unknown:
        raise ValueError(f"required pixel digests are absent from collected screenshots: {sorted(unknown)}")

    downloads: list[Download] = []
    deferred: set[str] = set()
    for digest, variants in sorted(variants_by_digest.items()):
        sizes = {variant.size for variant in variants}
        if len(sizes) != 1:
            raise ValueError(f"inconsistent BuildBuddy CAS sizes for screenshot {digest}")
        size = next(iter(sizes))
        if digest not in required_pixel_digests and size is not None and not variants[0].local_path.is_file():
            deferred.add(digest)
            continue
        if variants[0].local_path.is_file():
            continue
        candidate_source = variants[0].cas_source
        downloads.append(Download(candidate_source.uri, candidate_source.invocation, variants[0].local_path))
    logger.info("Downloading %d screenshot blobs from %d targets", len(downloads), len(tests))
    download_all(downloads, bbapi=bbapi, run=run)
    for digest, variants in variants_by_digest.items():
        if digest in deferred:
            continue
        source_path = variants[0].local_path
        for variant in variants[1:]:
            if variant.local_path != source_path:
                variant.local_path.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(source_path, variant.local_path)
    return ImageMaterialization(frozenset(deferred))


def _asset_identity(asset: CollectedAsset | ReviewAsset) -> tuple[str, str | None, str]:
    return asset.case_id, asset.checkpoint, asset.role


def _review_asset(
    asset: CollectedAsset, classification: Literal["unchanged", "modified", "new", "removed", "unstable"] | None = None
) -> ReviewAsset:
    return ReviewAsset(
        path=asset.review_filename,
        label=asset.label,
        case_id=asset.case_id,
        checkpoint=asset.checkpoint,
        role=asset.role,
        variants=[ReviewVariant(sha256=v.sha256, results=v.results) for v in asset.variants],
        candidate_sha256=asset.variants[0].sha256 if len(asset.variants) == 1 else None,
        classification=classification,
    )


def _classify_test_assets(
    test: CollectedVisualTest, baseline: ResolvedBaseline, baseline_source: BaselineSource, output_root: Path
) -> list[ReviewAsset]:
    """Compare structured identities and stage the shared images the review references."""
    baseline_by_identity = {_asset_identity(asset): asset for asset in baseline.metadata.assets}
    if len(baseline_by_identity) != len(baseline.metadata.assets):
        raise ValueError(f"{test.target_label}: duplicate identities in baseline metadata")
    enriched: list[ReviewAsset] = []
    stale = True if baseline.fallback else None

    def fetch_baseline(asset: ReviewAsset) -> tuple[bytes, str]:
        digest = asset.candidate_sha256
        if digest is None:
            raise ValueError(f"{test.target_label}: baseline has no image digest for {asset.case_id!r}")
        body = baseline_source.fetch(shared_image_key(digest))
        if body is None:
            raise ValueError(f"{test.target_label}: missing baseline image {digest}")
        if hashlib.sha256(body).hexdigest() != digest:
            raise ValueError(f"{test.target_label}: corrupted baseline image {digest}")
        return body, digest

    for asset in test.assets:
        if len(asset.variants) > 1:
            enriched.append(_review_asset(asset, "unstable"))
            continue
        baseline_asset = baseline_by_identity.get(_asset_identity(asset))
        if baseline_asset is None:
            enriched.append(_review_asset(asset, "new"))
            continue
        candidate = asset.variants[0]
        if not _requires_pixel_comparison(asset, baseline_asset):
            enriched.append(_review_asset(asset, "unchanged"))
            continue
        baseline_body, digest = fetch_baseline(baseline_asset)
        comparison = compare_pngs(candidate.local_path, baseline_body)
        if comparison.classification == "unchanged":
            enriched.append(_review_asset(asset, "unchanged"))
            continue
        result = _review_asset(asset, "modified")
        result.baseline_sha256 = _stage_shared_png(output_root, baseline_body, digest=digest)
        if comparison.diff_overlay is not None:
            with BytesIO() as overlay:
                comparison.diff_overlay.save(overlay, format="PNG")
                result.diff_sha256 = _stage_shared_png(output_root, overlay.getvalue())
        result.changed_fraction = comparison.changed_fraction
        result.changed_pixels = comparison.changed_pixels
        result.candidate_dimensions = list(comparison.actual_size)
        result.baseline_dimensions = list(comparison.baseline_size)
        result.dimension_changed = comparison.dimension_changed
        result.baseline_stale = stale
        enriched.append(result)
    candidate_identities = {_asset_identity(asset) for asset in test.assets}
    # An incomplete run cannot prove that any baseline screenshot was removed.
    if not test.issues:
        for identity, baseline_asset in baseline_by_identity.items():
            if identity in candidate_identities:
                continue
            baseline_body, digest = fetch_baseline(baseline_asset)
            removed = baseline_asset.model_copy(deep=True)
            removed.classification = "removed"
            removed.candidate_sha256 = None
            removed.baseline_sha256 = _stage_shared_png(output_root, baseline_body, digest=digest)
            removed.diff_sha256 = None
            removed.variants = []
            removed.baseline_stale = stale
            enriched.append(removed)
    return enriched


def _stage_shared_png(output_root: Path, body: bytes, *, digest: str | None = None) -> str:
    digest = digest or hashlib.sha256(body).hexdigest()
    destination = output_root / shared_image_key(digest)
    destination.parent.mkdir(parents=True, exist_ok=True)
    if destination.exists():
        if hashlib.sha256(destination.read_bytes()).hexdigest() != digest:
            raise ValueError(f"corrupt staged image at {destination}")
    else:
        with tempfile.TemporaryDirectory(dir=destination.parent) as staging:
            image = Path(staging) / destination.name
            image.write_bytes(body)
            image.replace(destination)
    return digest


def build_bundle(
    tests: list[CollectedVisualTest],
    output_root: Path,
    *,
    commit_sha: str,
    repository: str,
    base_sha: str | None = None,
    baseline_source: BaselineSource | None = None,
    resolved_baselines: dict[str, ResolvedBaseline | None] | None = None,
    image_materialization: ImageMaterialization | None = None,
) -> Path:
    if not FULL_SHA.fullmatch(commit_sha):
        raise ValueError("commit SHA must be the full 40-character lowercase SHA-1")
    if not tests:
        raise ValueError("cannot build a visual-review bundle without tests")

    bundle = output_root / REVIEW_PREFIX / commit_sha
    environment = templates()
    bundle.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(Path(__file__).with_name("gallery.css"), bundle / "gallery.css")
    shutil.copyfile(Path(__file__).with_name("gallery_sort.js"), bundle / "gallery_sort.js")
    shutil.copyfile(Path(__file__).with_name("gallery_slider.css"), bundle / "gallery_slider.css")
    shutil.copyfile(Path(__file__).with_name("gallery_slider.js"), bundle / "gallery_slider.js")
    review_tests: list[ReviewTest] = []
    for test in tests:
        target_dir = bundle / "tests" / test.slug
        target_dir.mkdir(parents=True, exist_ok=True)
        issues = list(test.issues)
        if not test.configuration:
            issues.append(
                ReviewIssue(
                    message="The Bazel configuration is unknown; comparison and baseline publication are unavailable."
                )
            )
        baseline: ResolvedBaseline | None = None
        comparable = bool(test.configuration)
        if base_sha and baseline_source is not None:
            baseline = (
                resolved_baselines[test.slug]
                if resolved_baselines is not None
                else resolve_baseline(test.slug, base_sha, baseline_source)
            )
            if baseline is not None and not _comparable_baseline(test, baseline):
                issues.append(
                    ReviewIssue(
                        message="The baseline and candidate configurations cannot be compared under bazel-configuration-exact-v1."
                    )
                )
                comparable = False
                assets = [
                    _review_asset(asset, "unstable" if len(asset.variants) > 1 else None) for asset in test.assets
                ]
            elif baseline is None:
                assets = [
                    _review_asset(asset, "unstable" if len(asset.variants) > 1 else "new" if comparable else None)
                    for asset in test.assets
                ]
            else:
                assets = _classify_test_assets(test, baseline, baseline_source, output_root)
        else:
            assets = [_review_asset(asset, "unstable" if len(asset.variants) > 1 else None) for asset in test.assets]
        for asset in test.assets:
            for variant in asset.variants:
                if (
                    image_materialization is not None
                    and variant.sha256 in image_materialization.cas_only_digests
                    and not variant.local_path.is_file()
                ):
                    continue
                try:
                    body = read_verified_png(variant.local_path, digest=variant.sha256, size=variant.size)
                except ValueError as error:
                    raise ValueError(f"{test.target_label}: {asset.case_id!r}: {error}") from error
                _stage_shared_png(output_root, body, digest=variant.sha256)
        review_test = ReviewTest(
            target_label=test.target_label,
            slug=test.slug,
            title=test.title,
            assets=assets,
            issues=issues,
            notices=test.notices,
            configuration=test.configuration,
            baseline_eligible=bool(test.configuration)
            and bool(test.assets)
            and not issues
            and all(len(a.variants) == 1 for a in test.assets),
            base_sha=(baseline.commit_sha if baseline is not None else base_sha) if comparable else None,
            merge_base_sha=base_sha,
            baseline_fallback=baseline.fallback if baseline is not None else None,
        )
        (target_dir / "metadata.json").write_text(review_test.model_dump_json(indent=2, exclude_none=True) + "\n")
        page = review_test_page_data(review_test, asset_base="", page_url="", shared_asset_base="../../../../")
        (target_dir / "index.html").write_text(
            environment.get_template("pr_visual_test.html.j2").render(
                repository=repository,
                commit_sha=commit_sha,
                gallery_stylesheet="../../gallery.css",
                gallery_slider_stylesheet="../../gallery_slider.css",
                gallery_slider_script="../../gallery_slider.js",
                **page,
            )
        )
        review_tests.append(review_test)

    metadata = ReviewBundleMetadata(repository=repository, commit_sha=commit_sha, tests=review_tests)
    (bundle / "metadata.json").write_text(metadata.model_dump_json(indent=2, exclude_none=True) + "\n")
    page_tests = [
        review_test_page_data(
            test, asset_base=f"tests/{test.slug}/", page_url=f"tests/{test.slug}/index.html", shared_asset_base="../../"
        )
        for test in sorted(review_tests, key=test_impact_key)
    ]
    (bundle / "index.html").write_text(
        environment.get_template("pr_visuals.html.j2").render(
            repository=repository, commit_sha=commit_sha, gallery_stylesheet="gallery.css", tests=page_tests
        )
    )
    return bundle


def upload_bundle(
    bundle: Path,
    *,
    staged_image_root: Path,
    bucket: str,
    key: str,
    client: S3Client,
    candidates: list[CollectedVisualTest] | None = None,
    bbapi: Path = Path("bbapi"),
    run: Runner = subprocess.run,
) -> None:
    prefix = key.strip("/")
    cache_control = "public,max-age=31536000,immutable"
    metadata = ReviewBundleMetadata.model_validate_json((bundle / "metadata.json").read_text())
    digests = {digest for test in metadata.tests for digest in test.image_digests()}
    sources: dict[str, ImageSource] = {}
    for test in candidates or []:
        for asset in test.assets:
            for variant in asset.variants:
                source = variant.cas_source
                previous = sources.setdefault(variant.sha256, source)
                if previous.size != variant.size:
                    raise ValueError(f"inconsistent BuildBuddy CAS sizes for screenshot {variant.sha256}")
    publish_shared_images(
        client,
        bucket=bucket,
        staged_image_root=staged_image_root,
        digests=digests,
        sources=sources,
        bbapi=bbapi,
        run=run,
        cache_control=cache_control,
    )
    paths = sorted(
        bundle.rglob("*"), key=lambda path: (path.name == "index.html", path == bundle / "index.html", path.as_posix())
    )
    logger.info("Uploading review metadata and pages")
    for path in paths:
        if not path.is_file():
            continue
        content_type = mimetypes.guess_type(path.name)[0] or "application/octet-stream"
        relative = path.relative_to(bundle).as_posix()
        client.upload_file(
            str(path),
            bucket,
            f"{prefix}/{relative}",
            ExtraArgs={"CacheControl": cache_control, "ContentType": content_type},
        )
