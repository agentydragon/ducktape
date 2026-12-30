from __future__ import annotations

import hashlib
import json
from dataclasses import replace
from io import BytesIO
from pathlib import Path
from threading import Event, Lock, Thread
from typing import TYPE_CHECKING, Any, cast

import pytest
import pytest_bazel
from botocore.exceptions import ClientError
from PIL import Image

from devinfra.pr_visuals.baseline import ResolvedBaseline, write_baseline_pointers
from devinfra.pr_visuals.bundle import (
    BuiltBundle,
    build_bundle,
    materialize_visual_tests,
    required_candidate_pixels,
    target_slug,
    upload_bundle,
)
from devinfra.pr_visuals.collected import CollectedAsset, CollectedVariant, CollectedVisualTest
from devinfra.pr_visuals.image_storage import S3_IMAGE_UPLOAD_WORKERS
from devinfra.pr_visuals.metadata import (
    BaselineMetadata,
    BaselinePointer,
    ClassificationCounts,
    ReviewAsset,
    ReviewBundleMetadata,
    ReviewIssue,
    ReviewResult,
    ReviewTest,
)
from devinfra.pr_visuals.publisher import diff_check
from devinfra.pr_visuals.testing.outputs import Blob, FakeArtifactRunner

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client
from devinfra.pr_visuals.testing.publisher import (
    FakeBaselineSource,
    asset_from_file,
    collected_test_from_files,
    comment_asset,
    png,
    review_test,
    single_asset_test,
)


def test_build_bundle_groups_tests_and_writes_target_pages(tmp_path: Path) -> None:
    source = tmp_path / "source"
    source.mkdir()
    image = png(source / "screen.png")
    test = collected_test_from_files("//example:visuals", "Example UI", [image], repository="agentydragon/ducktape")
    sha = "0123456789abcdef0123456789abcdef01234567"

    bundle = build_bundle([test], tmp_path / "site", commit_sha=sha, repository="agentydragon/ducktape")

    assert bundle.directory == tmp_path / "site" / "reviews-test-outputs" / sha
    assert "//example:visuals" in (bundle.directory / "index.html").read_text()
    target_page = bundle.directory / "tests" / test.slug / "index.html"
    assert f'id="{test.assets[0].review_filename}"' in target_page.read_text()
    digest = hashlib.sha256(image.read_bytes()).hexdigest()
    assert (tmp_path / "site" / "assets" / f"{digest}.png").read_bytes() == image.read_bytes()
    assert f"../../../../assets/{digest}.png" in target_page.read_text()
    assert not list(bundle.directory.rglob("*.png"))


def test_build_bundle_rejects_abbreviated_sha(tmp_path: Path) -> None:
    with pytest.raises(ValueError, match="full 40-character"):
        build_bundle([], tmp_path, commit_sha="0123456", repository="repo")


def test_target_slug_is_isolated_by_repository() -> None:
    label = "//example:visuals"
    first = target_slug(label, repository="owner/one")
    second = target_slug(label, repository="owner/two")
    assert first != second
    assert first.startswith("example-visuals-")


class PublishedObjects:
    def __init__(self) -> None:
        self.objects: dict[str, bytes] = {}
        self.puts: list[str] = []
        self.events: list[str] = []

    def head_object(self, **kwargs: str) -> dict[str, int]:
        key = kwargs["Key"]
        if key not in self.objects:
            raise ClientError({"Error": {"Code": "404"}}, "HeadObject")
        return {"ContentLength": len(self.objects[key])}

    def get_object(self, **kwargs: str) -> dict[str, BytesIO]:
        key = kwargs["Key"]
        if key not in self.objects:
            raise ClientError({"Error": {"Code": "NoSuchKey"}}, "GetObject")
        return {"Body": BytesIO(self.objects[key])}

    def put_object(self, **kwargs: Any) -> None:
        assert kwargs["IfNoneMatch"] == "*"
        assert kwargs["ContentType"] == "image/png"
        assert kwargs["CacheControl"].endswith("immutable")
        key = kwargs["Key"]
        assert key not in self.objects
        self.puts.append(key)
        self.objects[key] = kwargs["Body"]
        self.events.append(key)

    def upload_file(self, path: str, bucket: str, key: str, **kwargs: dict[str, str]) -> None:
        assert kwargs["ExtraArgs"]["CacheControl"].endswith("immutable")
        self.objects[key] = Path(path).read_bytes()
        self.events.append(key)


def _upload(bundle: BuiltBundle, client: PublishedObjects, **kwargs: Any) -> None:
    upload_bundle(bundle, bucket="visuals", client=cast("S3Client", client), **kwargs)


def test_upload_reuses_shared_images_and_publishes_indexes_last(tmp_path: Path) -> None:
    source = single_asset_test(tmp_path / "source")
    client = PublishedObjects()
    for sha in ("a" * 40, "b" * 40):
        bundle = build_bundle([source], tmp_path / "site", commit_sha=sha, repository="r")
        client.events.clear()
        _upload(bundle, client)
        published = client.objects[f"reviews-test-outputs/{sha}/metadata.json"]
        assert ReviewBundleMetadata.model_validate_json(published) == bundle.metadata
        if sha == "a" * 40:
            assert client.events[0].startswith("assets/")
        first_index = next(index for index, key in enumerate(client.events) if key.endswith("index.html"))
        assert all(not key.endswith("index.html") for key in client.events[:first_index])
        assert client.events[-1] == f"reviews-test-outputs/{sha}/index.html"
    assert len(client.puts) == 1
    assert client.objects[client.puts[0]] == source.assets[0].variants[0].local_path.read_bytes()
    assert not any(key.startswith("commits/") for key in client.objects)


def test_changed_metadata_blocks_upload_before_publishing_images(tmp_path: Path) -> None:
    source = single_asset_test(tmp_path / "source")
    bundle = build_bundle([source], tmp_path / "site", commit_sha="a" * 40, repository="r")
    (bundle.directory / "metadata.json").write_text("{}")
    client = PublishedObjects()
    with pytest.raises(ValueError, match="staged review metadata"):
        _upload(bundle, client)
    assert not client.events


def _unmaterialized_test(directory: Path, body: bytes, *, label: str = "//ex:visuals") -> CollectedVisualTest:
    digest = hashlib.sha256(body).hexdigest()
    asset = CollectedAsset(
        "publisher/test_publisher.py::test_screen",
        None,
        "screenshot",
        "screen",
        [
            CollectedVariant(
                directory / "screen.png",
                digest,
                [
                    ReviewResult(
                        invocation="test-invocation",
                        configuration="cfg",
                        run=1,
                        shard=1,
                        attempt=1,
                        status="PASSED",
                        uri=Blob(body).uri,
                    )
                ],
                len(body),
            )
        ],
    )
    return CollectedVisualTest(label, target_slug(label, repository="r"), label, [asset], "cfg", [])


def test_published_cas_image_skips_candidate_download_and_keeps_fresh_provenance(tmp_path: Path) -> None:
    body = png(tmp_path / "source.png").read_bytes()
    tests = [_unmaterialized_test(tmp_path / "candidate", body, label=label) for label in ("//a:visual", "//b:visual")]
    deferred = materialize_visual_tests(
        tests, required_pixel_digests=set(), run=lambda *_a, **_k: pytest.fail("downloaded")
    )
    bundle = build_bundle(tests, tmp_path / "site", commit_sha="a" * 40, repository="r", image_materialization=deferred)

    class CountingBucket(PublishedObjects):
        def __init__(self) -> None:
            super().__init__()
            self.heads: list[str] = []

        def head_object(self, **kwargs: str) -> dict[str, int]:
            self.heads.append(kwargs["Key"])
            return super().head_object(**kwargs)

    client = CountingBucket()
    image_key = f"assets/{hashlib.sha256(body).hexdigest()}.png"
    client.objects[image_key] = body
    _upload(bundle, client, run=lambda *_a, **_k: pytest.fail("downloaded"))

    assert client.heads == [image_key]
    assert client.puts == []
    assert not any(test.assets[0].variants[0].local_path.exists() for test in tests)
    metadata = ReviewBundleMetadata.model_validate_json((bundle.directory / "metadata.json").read_text())
    assert [test.assets[0].variants[0].results[0].invocation for test in metadata.tests] == [
        "test-invocation",
        "test-invocation",
    ]
    assert client.events[-1] == f"{bundle.key}/index.html"


def test_existing_historical_image_is_reused_without_revalidating_png(tmp_path: Path) -> None:
    body = b"historical non-PNG bytes"
    test = _unmaterialized_test(tmp_path / "candidate", body)
    deferred = materialize_visual_tests([test], required_pixel_digests=set())
    bundle = build_bundle(
        [test], tmp_path / "site", commit_sha="a" * 40, repository="r", image_materialization=deferred
    )
    client = PublishedObjects()
    client.objects[f"assets/{hashlib.sha256(body).hexdigest()}.png"] = body

    _upload(bundle, client, run=lambda *_a, **_k: pytest.fail("downloaded"))
    assert client.puts == []
    assert client.events[-1] == f"{bundle.key}/index.html"


@pytest.mark.parametrize("deferred", [False, True], ids=["staging", "upload"])
@pytest.mark.parametrize(
    ("invalid", "message"), [("digest", "does not match"), ("size", "has size"), ("format", "is not PNG")]
)
def test_candidate_image_must_be_verified_before_page_publication(
    tmp_path: Path, invalid: str, message: str, deferred: bool
) -> None:
    good = png(tmp_path / "source.png").read_bytes()
    advertised = b"not a png" if invalid == "format" else good
    delivered = b"other bytes" if invalid == "digest" else advertised
    test = _unmaterialized_test(tmp_path / "candidate", advertised)
    variants = test.assets[0].variants
    if invalid == "size":
        variants[0] = replace(variants[0], size=len(delivered) + 1)
    run = FakeArtifactRunner({Blob(advertised).uri: delivered})
    materialization = materialize_visual_tests(
        [test], required_pixel_digests=set() if deferred else {variants[0].sha256}, run=run
    )
    output = tmp_path / "site"
    if not deferred:
        with pytest.raises(ValueError, match=message):
            build_bundle([test], output, commit_sha="a" * 40, repository="r", image_materialization=materialization)
        assert not (output / "assets").exists()
        return

    bundle = build_bundle([test], output, commit_sha="a" * 40, repository="r", image_materialization=materialization)
    client = PublishedObjects()

    with pytest.raises(ValueError, match=message):
        _upload(bundle, client, run=run)
    assert client.events == []


def test_missing_cas_image_is_downloaded_once_for_duplicate_targets(tmp_path: Path) -> None:
    body = png(tmp_path / "source.png").read_bytes()
    tests = [_unmaterialized_test(tmp_path / "candidate", body, label=label) for label in ("//a:visual", "//b:visual")]
    deferred = materialize_visual_tests(tests, required_pixel_digests=set())
    bundle = build_bundle(tests, tmp_path / "site", commit_sha="a" * 40, repository="r", image_materialization=deferred)
    run = FakeArtifactRunner({Blob(body).uri: body})

    client = PublishedObjects()
    _upload(bundle, client, run=run)
    assert len(run.manifests) == 1
    assert len(run.manifests[0]) == 1
    assert len(client.puts) == 1
    assert client.events[-1] == f"{bundle.key}/index.html"


def test_wrong_size_existing_image_cannot_publish_a_review(tmp_path: Path) -> None:
    body = png(tmp_path / "source.png").read_bytes()
    test = _unmaterialized_test(tmp_path / "candidate", body)
    deferred = materialize_visual_tests([test], required_pixel_digests=set())
    bundle = build_bundle(
        [test], tmp_path / "site", commit_sha="a" * 40, repository="r", image_materialization=deferred
    )
    image_key = f"assets/{hashlib.sha256(body).hexdigest()}.png"

    class WrongSizeBucket(PublishedObjects):
        def put_object(self, **kwargs: Any) -> None:
            raise ClientError({"Error": {"Code": "PreconditionFailed"}}, "PutObject")

    client = WrongSizeBucket()
    client.objects[image_key] = b"wrong size"
    with pytest.raises(ValueError, match="wrong size"):
        _upload(bundle, client, run=FakeArtifactRunner({Blob(body).uri: body}))
    assert client.events == []


@pytest.mark.parametrize("changed", [False, True])
def test_pr_materializes_only_a_candidate_that_needs_pixel_comparison(tmp_path: Path, changed: bool) -> None:
    candidate_body = png(tmp_path / "candidate-source.png").read_bytes()
    baseline_body = png(tmp_path / "baseline-source.png", (90, 80, 70, 255)).read_bytes() if changed else candidate_body
    test = _unmaterialized_test(tmp_path / "candidate", candidate_body)
    asset = test.assets[0]
    baseline_digest = hashlib.sha256(baseline_body).hexdigest()
    baseline = BaselineMetadata(
        assets=[
            ReviewAsset(
                path=asset.review_filename, label=asset.label, case_id=asset.case_id, candidate_sha256=baseline_digest
            )
        ],
        baseline_eligible=True,
        configuration="cfg",
    )
    source = FakeBaselineSource({f"assets/{baseline_digest}.png": baseline_body})
    resolved: dict[str, ResolvedBaseline | None] = {
        test.slug: ResolvedBaseline(commit_sha="b" * 40, metadata=baseline, fallback=False)
    }
    run = FakeArtifactRunner({Blob(candidate_body).uri: candidate_body})

    deferred = materialize_visual_tests(
        [test], required_pixel_digests=required_candidate_pixels([test], resolved), run=run
    )
    bundle = build_bundle(
        [test],
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="r",
        base_sha="b" * 40,
        baseline_source=source,
        resolved_baselines=resolved,
        image_materialization=deferred,
    )
    review = bundle.metadata.tests[0]
    assert review.assets[0].classification == ("modified" if changed else "unchanged")
    assert len(run.manifests) == int(changed)
    assert test.assets[0].variants[0].local_path.exists() == changed


@pytest.mark.parametrize(
    ("stage", "code"), [("head", "AccessDenied"), ("put", "InternalError"), ("put", "PreconditionFailed")]
)
def test_shared_image_upload_errors_do_not_publish_broken_reviews(tmp_path: Path, stage: str, code: str) -> None:
    source = single_asset_test(tmp_path / "source")
    bundle = build_bundle([source], tmp_path / "site", commit_sha="a" * 40, repository="r")

    class RacingOrFailingS3(PublishedObjects):
        def head_object(self, **kwargs: str) -> dict[str, int]:
            if stage == "head":
                raise ClientError({"Error": {"Code": code}}, "HeadObject")
            return super().head_object(**kwargs)

        def put_object(self, **kwargs: Any) -> None:
            if code == "PreconditionFailed":
                self.objects[kwargs["Key"]] = kwargs["Body"]
            raise ClientError({"Error": {"Code": code}}, "PutObject")

    client = RacingOrFailingS3()
    if code == "PreconditionFailed":
        _upload(bundle, client)
        assert client.events[-1] == f"{bundle.key}/index.html"
    else:
        with pytest.raises(ClientError):
            _upload(bundle, client)
        assert not client.events


def test_build_bundle_classifies_structured_assets_against_eligible_baseline(tmp_path: Path) -> None:
    base_sha = "f" * 40
    candidate_dir = tmp_path / "candidate"
    candidate_dir.mkdir()
    candidate = collected_test_from_files(
        "//ex:visuals",
        "Ex",
        [
            png(candidate_dir / "same.png"),
            png(candidate_dir / "changed.png", (40, 50, 60, 255)),
            png(candidate_dir / "added.png", (1, 2, 3, 255)),
        ],
    )
    baseline_dir = tmp_path / "baseline"
    baseline_dir.mkdir()
    baseline_assets = [
        asset_from_file(png(baseline_dir / "same.png")),
        asset_from_file(png(baseline_dir / "changed.png", (70, 80, 90, 255))),
        asset_from_file(png(baseline_dir / "gone.png", (5, 6, 7, 255))),
    ]
    baseline_records = [
        ReviewAsset(
            path=asset.review_filename,
            label=asset.label,
            case_id=asset.case_id,
            checkpoint=asset.checkpoint,
            role=asset.role,
            candidate_sha256=asset.variants[0].sha256,
        )
        for asset in baseline_assets
    ]
    # This baseline is a parent PR's review. One screenshot returns in the
    # child and the other stays absent.
    baseline_records.extend(
        ReviewAsset(
            path=asset.review_filename,
            label=asset.label,
            case_id=asset.case_id,
            checkpoint=asset.checkpoint,
            role=asset.role,
            baseline_sha256=asset.variants[0].sha256,
            classification="removed",
        )
        for asset in (candidate.assets[-1], asset_from_file(png(baseline_dir / "previously-removed.png")))
    )
    objects = {
        f"reviews-test-outputs/{base_sha}/tests/{candidate.slug}/metadata.json": BaselineMetadata(
            assets=baseline_records, baseline_eligible=True, configuration="cfg"
        )
        .model_dump_json()
        .encode(),
        **{
            f"assets/{asset.variants[0].sha256}.png": asset.variants[0].local_path.read_bytes()
            for asset in baseline_assets
        },
    }
    bundle = build_bundle(
        [candidate],
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="r",
        base_sha=base_sha,
        baseline_source=FakeBaselineSource(objects),
    )
    metadata = bundle.metadata
    by_label = {asset.label: asset for asset in metadata.tests[0].assets}
    assert {label: asset.classification for label, asset in by_label.items()} == {
        "same": "unchanged",
        "changed": "modified",
        "added": "new",
        "gone": "removed",
    }
    assert metadata.tests[0].summary == ClassificationCounts(modified=1, new=1, removed=1, unchanged=1)
    assert metadata.tests[0].baseline_eligible
    assert by_label["gone"].candidate_sha256 is None
    staged = tmp_path / "site" / "assets"
    for label, name in [("changed", "changed.png"), ("gone", "gone.png")]:
        baseline_body = (baseline_dir / name).read_bytes()
        digest = hashlib.sha256(baseline_body).hexdigest()
        assert by_label[label].baseline_sha256 == digest
        assert (staged / f"{digest}.png").read_bytes() == baseline_body
    overlay = staged / f"{by_label['changed'].diff_sha256}.png"
    with Image.open(overlay) as image:
        assert image.getpixel((0, 0)) == (255, 0, 0, 255)
    assert by_label["gone"].diff_sha256 is None
    assert not list(bundle.directory.rglob("*.png"))


def test_exact_candidate_digest_skips_baseline_payload_read(tmp_path: Path) -> None:
    candidate = single_asset_test(tmp_path / "candidate")
    asset = candidate.assets[0]
    digest = asset.variants[0].sha256
    base_sha = "f" * 40
    metadata = BaselineMetadata(
        assets=[
            ReviewAsset(path=asset.review_filename, label=asset.label, case_id=asset.case_id, candidate_sha256=digest)
        ],
        baseline_eligible=True,
        configuration="cfg",
    )

    class Source:
        def __init__(self) -> None:
            self.fetches: list[str] = []

        def fetch(self, key: str) -> bytes | None:
            self.fetches.append(key)
            if key == f"reviews-test-outputs/{base_sha}/tests/{candidate.slug}/metadata.json":
                return metadata.model_dump_json().encode()
            return None

    source = Source()
    bundle = build_bundle(
        [candidate], tmp_path / "site", commit_sha="a" * 40, repository="r", base_sha=base_sha, baseline_source=source
    )
    review = bundle.metadata
    assert review.tests[0].assets[0].classification == "unchanged"
    assert f"assets/{digest}.png" not in source.fetches


@pytest.mark.parametrize("changed", [False, True])
def test_baseline_from_another_configuration_is_still_compared(tmp_path: Path, changed: bool) -> None:
    candidate = single_asset_test(tmp_path / "candidate")
    base_sha = "f" * 40
    asset = candidate.assets[0]
    baseline_body = (
        png(tmp_path / "baseline.png", (90, 80, 70, 255)) if changed else asset.variants[0].local_path
    ).read_bytes()
    digest = hashlib.sha256(baseline_body).hexdigest()
    metadata = BaselineMetadata(
        assets=[
            ReviewAsset(path=asset.review_filename, label=asset.label, case_id=asset.case_id, candidate_sha256=digest)
        ],
        baseline_eligible=True,
        configuration="other",
    )
    baselines: dict[str, ResolvedBaseline | None] = {
        candidate.slug: ResolvedBaseline(commit_sha=base_sha, metadata=metadata, fallback=False)
    }
    assert required_candidate_pixels([candidate], baselines) == ({asset.variants[0].sha256} if changed else set())
    bundle = build_bundle(
        [candidate],
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="r",
        base_sha=base_sha,
        baseline_source=FakeBaselineSource({f"assets/{digest}.png": baseline_body}),
        resolved_baselines=baselines,
    )
    review = bundle.metadata.tests[0]
    assert review.assets[0].classification == ("modified" if changed else "unchanged")
    assert review.configuration_changed
    assert not review.issues
    assert review.baseline_eligible


def test_repeated_tests_explain_another_configuration(tmp_path: Path) -> None:
    """Repeating one test changes the configuration ID of the others in the invocation too."""
    once = single_asset_test(tmp_path / "once", "//ex:once")
    repeated = single_asset_test(tmp_path / "repeated", "//ex:repeated")
    variant = repeated.assets[0].variants[0]
    variant.results.append(variant.results[0].model_copy(update={"run": 2}))
    baselines: dict[str, ResolvedBaseline | None] = {
        test.slug: ResolvedBaseline(
            commit_sha="f" * 40,
            metadata=BaselineMetadata(assets=[], baseline_eligible=True, configuration="other"),
            fallback=False,
        )
        for test in (once, repeated)
    }
    bundle = build_bundle(
        [once, repeated],
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="r",
        base_sha="f" * 40,
        baseline_source=FakeBaselineSource({}),
        resolved_baselines=baselines,
    )
    assert not any(test.configuration_changed for test in bundle.metadata.tests)


def test_unknown_candidate_configuration_is_not_compared(tmp_path: Path) -> None:
    base_sha = "f" * 40
    image = png(tmp_path / "screen.png")
    candidate = collected_test_from_files("//ex:visuals", "Ex", [image], configuration=None)
    asset = candidate.assets[0]
    metadata = BaselineMetadata(
        assets=[
            ReviewAsset(
                path=asset.review_filename,
                label=asset.label,
                case_id=asset.case_id,
                candidate_sha256=asset.variants[0].sha256,
            )
        ],
        baseline_eligible=True,
        configuration="cfg",
    )
    objects = {
        f"reviews-test-outputs/{base_sha}/tests/{candidate.slug}/metadata.json": metadata.model_dump_json().encode()
    }
    bundle = build_bundle(
        [candidate],
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="r",
        base_sha=base_sha,
        baseline_source=FakeBaselineSource(objects),
    )
    review = bundle.metadata.tests[0]
    assert review.assets[0].classification is None
    assert review.issues
    assert not review.baseline_eligible


def test_incomplete_result_cannot_advance_baseline(tmp_path: Path) -> None:
    candidate = single_asset_test(tmp_path / "candidate")
    incomplete = CollectedVisualTest(
        candidate.target_label,
        candidate.slug,
        candidate.title,
        candidate.assets,
        candidate.configuration,
        [ReviewIssue(message="incomplete result coverage")],
    )
    bundle = build_bundle([incomplete], tmp_path / "site", commit_sha="b" * 40, repository="r")
    review = bundle.metadata.tests[0]
    assert not review.baseline_eligible
    assert any(issue.message == "incomplete result coverage" for issue in review.issues)


def test_unstable_variants_keep_all_images_and_disqualify_baseline(tmp_path: Path) -> None:
    source = tmp_path / "variants"
    source.mkdir()
    first = asset_from_file(png(source / "first.png"), case_id="ui/test_visual.py::test_screen")
    second = asset_from_file(png(source / "second.png", (90, 80, 70, 255)), case_id=first.case_id)
    unstable = CollectedAsset(first.case_id, None, "screenshot", "screen", [first.variants[0], second.variants[0]])
    candidate = CollectedVisualTest(
        "//ex:visuals", target_slug("//ex:visuals", repository="r"), "Ex", [unstable], "cfg", []
    )
    bundle = build_bundle(
        [candidate],
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="r",
        base_sha="f" * 40,
        baseline_source=FakeBaselineSource({}),
    )
    review = bundle.metadata.tests[0]
    assert review.assets[0].classification == "unstable"
    assert len(review.assets[0].variants) == 2
    assert review.assets[0].candidate_sha256 is None
    assert not review.baseline_eligible
    assert review.summary is not None
    assert review.summary.unstable == 1
    for variant in review.assets[0].variants:
        assert (tmp_path / "site" / "assets" / f"{variant.sha256}.png").is_file()


def test_upload_image_checks_are_bounded_and_drained_before_review_uploads(tmp_path: Path) -> None:
    source_dir = tmp_path / "candidate"
    source_dir.mkdir()
    paths = [
        png(source_dir / f"screen-{index}.png", (index, 20, 30, 255)) for index in range(S3_IMAGE_UPLOAD_WORKERS + 4)
    ]
    test = collected_test_from_files("//ex:visuals", "Ex", paths)
    bundle = build_bundle([test], tmp_path / "site", commit_sha="a" * 40, repository="r")

    class BlockingS3(PublishedObjects):
        def __init__(self) -> None:
            super().__init__()
            self.all_workers_started = Event()
            self.release = Event()
            self.lock = Lock()
            self.active = 0
            self.max_active = 0
            self.head_calls: list[str] = []
            self.review_uploads: list[str] = []

        def head_object(self, **kwargs: str) -> dict[str, int]:
            key = kwargs["Key"]
            with self.lock:
                self.active += 1
                self.max_active = max(self.max_active, self.active)
                self.head_calls.append(key)
                if self.active >= S3_IMAGE_UPLOAD_WORKERS:
                    self.all_workers_started.set()
            try:
                if not self.release.wait(timeout=5):
                    raise TimeoutError("test did not release blocked image checks")
            finally:
                with self.lock:
                    self.active -= 1
            raise ClientError({"Error": {"Code": "404"}}, "HeadObject")

        def upload_file(self, path: str, bucket: str, key: str, **kwargs: dict[str, str]) -> None:
            self.review_uploads.append(key)
            super().upload_file(path, bucket, key, **kwargs)

    client = BlockingS3()
    failures: list[Exception] = []

    def publish() -> None:
        try:
            _upload(bundle, client)
        except Exception as error:
            failures.append(error)

    publisher_thread = Thread(target=publish)
    publisher_thread.start()
    try:
        assert client.all_workers_started.wait(timeout=5), "all configured image workers did not start"
        with client.lock:
            assert client.active == S3_IMAGE_UPLOAD_WORKERS
            assert client.max_active == S3_IMAGE_UPLOAD_WORKERS
        assert client.events == []
        assert client.review_uploads == []
    finally:
        client.release.set()
    publisher_thread.join(timeout=10)

    assert not publisher_thread.is_alive()
    assert failures == []
    image_keys = {
        f"assets/{asset.candidate_sha256}.png"
        for review_test in bundle.metadata.tests
        for asset in review_test.assets
        if asset.candidate_sha256 is not None
    }
    assert len(image_keys) > S3_IMAGE_UPLOAD_WORKERS
    assert len(client.head_calls) == len(image_keys)
    assert client.max_active == S3_IMAGE_UPLOAD_WORKERS
    assert set(client.events[: len(image_keys)]) == image_keys
    assert all(key.startswith(f"{bundle.key}/") for key in client.events[len(image_keys) :])
    assert client.events[-1] == f"{bundle.key}/index.html"


def test_upload_bundle_waits_for_all_image_checks_before_propagating_failure(tmp_path: Path) -> None:
    source_dir = tmp_path / "candidate"
    source_dir.mkdir()
    paths = [png(source_dir / f"screen-{index}.png", (index, 20, 30, 255)) for index in range(4)]
    test = collected_test_from_files("//ex:visuals", "Ex", paths)
    bundle = build_bundle([test], tmp_path / "site", commit_sha="a" * 40, repository="r")
    metadata = bundle.metadata
    image_keys = {
        f"assets/{asset.candidate_sha256}.png"
        for review_test in metadata.tests
        for asset in review_test.assets
        if asset.candidate_sha256 is not None
    }
    failed_key = min(image_keys)

    class OneFailureS3(PublishedObjects):
        def __init__(self) -> None:
            super().__init__()
            self.head_calls: list[str] = []

        def head_object(self, **kwargs: str) -> dict[str, int]:
            key = kwargs["Key"]
            self.head_calls.append(key)
            if key == failed_key:
                raise ClientError({"Error": {"Code": "AccessDenied"}}, "HeadObject")
            return {"ContentLength": (bundle.site / key).stat().st_size}

    client = OneFailureS3()
    with pytest.raises(ClientError, match="HeadObject"):
        _upload(bundle, client)

    assert set(client.head_calls) == image_keys
    assert client.events == []


@pytest.mark.parametrize("pointer_fallback", [False, True])
def test_shared_images_are_reused_across_targets_and_new_baselines(tmp_path: Path, pointer_fallback: bool) -> None:
    site = tmp_path / "site"
    first = single_asset_test(tmp_path / "first", label="//a:visual")
    second = single_asset_test(tmp_path / "second", label="//b:visual")
    base_sha = "a" * 40
    base = build_bundle([first, second], site, commit_sha=base_sha, repository="r")
    metadata = base.metadata
    digest = metadata.tests[0].assets[0].candidate_sha256
    assert digest == metadata.tests[1].assets[0].candidate_sha256
    assert len(list((site / "assets").glob("*.png"))) == 1
    objects = {path.relative_to(site).as_posix(): path.read_bytes() for path in site.rglob("*") if path.is_file()}
    if pointer_fallback:
        for test in (first, second):
            objects[f"baselines/reviews-test-outputs/{test.slug}.json"] = (
                BaselinePointer(commit_sha=base_sha).model_dump_json().encode()
            )
    new_second = single_asset_test(tmp_path / "second-new", label="//b:visual")
    changed_path = new_second.assets[0].variants[0].local_path
    png(changed_path, (20, 30, 40, 255))
    new_second = collected_test_from_files("//b:visual", "Ex", [changed_path])
    head = build_bundle(
        [first, new_second],
        site,
        commit_sha="b" * 40,
        repository="r",
        base_sha="c" * 40 if pointer_fallback else base_sha,
        baseline_source=FakeBaselineSource(objects),
    )
    review = head.metadata
    assert review.tests[0].assets[0].classification == "unchanged"
    assert review.tests[0].baseline_fallback == pointer_fallback
    assert review.tests[1].assets[0].classification == "modified"
    assert review.tests[1].assets[0].baseline_sha256 == digest
    assert len(list((site / "assets").glob("*.png"))) == 3


def test_build_bundle_falls_back_to_eligible_devel_pointer(tmp_path: Path) -> None:
    candidate = single_asset_test(tmp_path / "candidate")
    base_sha = "f" * 40
    pointer_sha = "a" * 40
    baseline_path = png(tmp_path / "baseline.png", (99, 99, 99, 255))
    baseline_digest = hashlib.sha256(baseline_path.read_bytes()).hexdigest()
    asset = candidate.assets[0]
    baseline = BaselineMetadata(
        assets=[
            ReviewAsset(
                path=asset.review_filename, label=asset.label, case_id=asset.case_id, candidate_sha256=baseline_digest
            )
        ],
        baseline_eligible=True,
        configuration="cfg",
    )
    objects = {
        f"baselines/reviews-test-outputs/{candidate.slug}.json": BaselinePointer(commit_sha=pointer_sha)
        .model_dump_json()
        .encode(),
        f"reviews-test-outputs/{pointer_sha}/tests/{candidate.slug}/metadata.json": baseline.model_dump_json().encode(),
        f"assets/{baseline_digest}.png": baseline_path.read_bytes(),
    }
    bundle = build_bundle(
        [candidate],
        tmp_path / "site",
        commit_sha="b" * 40,
        repository="r",
        base_sha=base_sha,
        baseline_source=FakeBaselineSource(objects),
    )
    review = bundle.metadata.tests[0]
    assert review.base_sha == pointer_sha
    assert review.baseline_fallback
    assert review.assets[0].classification == "modified"
    assert review.assets[0].baseline_stale
    assert review.merge_base_sha == base_sha


def test_build_bundle_all_new_when_no_baseline_anywhere(tmp_path: Path) -> None:
    test = single_asset_test(tmp_path / "candidate")
    base_sha = "fedcba9876543210fedcba9876543210fedcba98"

    bundle = build_bundle(
        [test],
        tmp_path / "site",
        commit_sha="0123456789abcdef0123456789abcdef01234567",
        repository="r",
        base_sha=base_sha,
        baseline_source=FakeBaselineSource({}),
    )

    metadata = json.loads((bundle.directory / "tests" / test.slug / "metadata.json").read_text())
    assert metadata["base_sha"] == base_sha
    assert "baseline_fallback" not in metadata
    assert metadata["assets"][0]["classification"] == "new"
    assert "summary" not in metadata
    old_metadata = metadata | {"summary": {"modified": 1}}
    assert ReviewTest.model_validate(old_metadata).summary == ClassificationCounts(new=1)
    assert "preview" not in metadata
    index = (bundle.directory / "index.html").read_text()
    assert "0 modified, 1 new, 0 removed, 0 unchanged, 0 unstable" in index
    assert f'href="tests/{test.slug}/index.html#{metadata["assets"][0]["path"]}"' in index
    assert "(new)</figcaption>" in index


def test_write_baseline_pointers_puts_mutable_json() -> None:
    class FakeS3:
        def __init__(self) -> None:
            self.puts: list[dict[str, object]] = []

        def put_object(self, **kwargs: object) -> None:
            self.puts.append(kwargs)

    client = FakeS3()
    sha = "0123456789abcdef0123456789abcdef01234567"
    write_baseline_pointers(["slug-a", "slug-b"], commit_sha=sha, bucket="visuals", client=cast("S3Client", client))

    assert [put["Key"] for put in client.puts] == [
        "baselines/reviews-test-outputs/slug-a.json",
        "baselines/reviews-test-outputs/slug-b.json",
    ]
    for put in client.puts:
        assert put["Bucket"] == "visuals"
        assert put["CacheControl"] == "no-cache"
        assert put["ContentType"] == "application/json"
        body = put["Body"]
        assert isinstance(body, bytes)
        assert BaselinePointer.model_validate_json(body).commit_sha == sha


def test_diff_check_conclusions() -> None:
    def compared(*classifications: str) -> ReviewTest:
        return review_test(
            *[
                comment_asset(path=f"{index}.png", label=classification, classification=classification)
                for index, classification in enumerate(classifications)
            ]
        )

    assert diff_check([review_test(merge_base_sha=None)]) is None

    clean = diff_check([compared("new", "unchanged")])
    assert clean is not None
    assert clean[0] == "success"

    changed = diff_check([compared("modified")])
    assert changed is not None
    assert changed[0] == "neutral"

    removed_only = diff_check([compared("removed")])
    assert removed_only is not None
    assert removed_only[0] == "neutral"


if __name__ == "__main__":
    pytest_bazel.main()
