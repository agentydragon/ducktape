from __future__ import annotations

import hashlib
import json
import subprocess
from dataclasses import replace
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.pr_visuals.artifacts import BESTestSummary, BuildBuddyArtifact
from devinfra.pr_visuals.bundle import build_bundle, collect_visual_tests, materialize_visual_tests, target_slug
from devinfra.pr_visuals.collected import CollectedAsset, CollectedVariant, CollectedVisualTest
from devinfra.pr_visuals.collection import CollectedOutputs, CollectionIssue, OutputKey, ResultCoverage, ResultKey
from devinfra.pr_visuals.github_comment import success_comment_body
from devinfra.pr_visuals.metadata import ReviewBundleMetadata, ReviewIssue, ReviewIssueSource, ReviewResult
from devinfra.pr_visuals.targets import list_ci_failures
from devinfra.pr_visuals.testing.outputs import Blob, FakeArtifactRunner, output_observation, result_artifact
from devinfra.pr_visuals.testing.publisher import FakeBaselineSource, png, single_asset_test
from devinfra.testing.output_writer import BoundTestOutputs


def test_collection_preserves_case_and_checkpoint_identity(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    body = b"png"
    observations = tuple(
        output_observation(
            body,
            key=OutputKey("owner/repo", "//ui:visual", case_id, None, "screenshot"),
            result=ResultKey("invocation", "//ui:visual", "cfg", 1, 1, 1),
        )
        for case_id in ("a/test_visual.py::test_same", "b/test_visual.py::test_same")
    )
    coverage = ResultCoverage(observations[0].result, "PASSED", "PASSED", 2, True, ())
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs",
        lambda *_a, **_k: CollectedOutputs(observations, observations, (coverage,), (), True),
    )
    tests = collect_visual_tests(["invocation"], tmp_path / "tests", repository="owner/repo")
    assert len(tests) == 1
    assert {asset.case_id for asset in tests[0].assets} == {
        "a/test_visual.py::test_same",
        "b/test_visual.py::test_same",
    }
    assert {asset.checkpoint for asset in tests[0].assets} == {None}
    assert len({asset.review_filename for asset in tests[0].assets}) == 2
    assert all(not asset.variants[0].local_path.exists() for asset in tests[0].assets)
    materialize_visual_tests(
        tests, required_pixel_digests={hashlib.sha256(body).hexdigest()}, run=FakeArtifactRunner({Blob(body).uri: body})
    )
    assert all(asset.variants[0].local_path.read_bytes() == body for asset in tests[0].assets)


@pytest.mark.parametrize("conflict", [False, True])
def test_identical_screenshots_across_targets_share_one_download(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, conflict: bool
) -> None:
    body = png(tmp_path / "source.png").read_bytes()
    blob = Blob(body)
    observations = [
        output_observation(
            body,
            key=OutputKey("owner/repo", target, "case", None, "screenshot"),
            result=ResultKey(invocation, target, "cfg", 1, 1, 1),
        )
        for target, invocation in (("//ui:desktop", "first"), ("//ui:mobile", "second"))
    ]
    if conflict:
        observations[1] = replace(observations[1], size=len(body) + 1)
    results = tuple(ResultCoverage(o.result, "PASSED", "PASSED", 1, True, ()) for o in observations)
    collected = CollectedOutputs(tuple(observations), tuple(observations), results, (), True)
    monkeypatch.setattr("devinfra.pr_visuals.bundle.collect_outputs", lambda *_a, **_k: collected)
    if conflict:
        with pytest.raises(ValueError, match="inconsistent BuildBuddy CAS sizes"):
            collect_visual_tests(["first", "second"], tmp_path / "tests", repository="owner/repo")
        return

    tests = collect_visual_tests(["first", "second"], tmp_path / "tests", repository="owner/repo")
    run = FakeArtifactRunner({blob.uri: body})
    materialize_visual_tests(tests, required_pixel_digests={blob.digest}, run=run)
    assert [len(manifest) for manifest in run.manifests] == [1]
    variants = [test.assets[0].variants[0] for test in tests]
    assert [v.results[0].invocation for v in variants] == ["first", "second"]
    assert variants[0].local_path == variants[1].local_path
    assert variants[0].local_path.read_bytes() == body


def test_collection_marks_variant_and_target_status_issues(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    first, second = b"one", b"two"
    observations = tuple(
        output_observation(
            body,
            key=OutputKey("owner/repo", "//ui:visual", "a/test_visual.py::test_same", "expanded", "screenshot"),
            result=ResultKey("invocation", "//ui:visual", "cfg", run_number, 1, 1),
        )
        for run_number, body in enumerate((first, second), start=1)
    )
    coverage = (
        ResultCoverage(
            observations[0].result,
            "PASSED",
            "FAILED",
            1,
            True,
            (CollectionIssue("target overall status FAILED", result=observations[0].result),),
        ),
        ResultCoverage(
            observations[1].result,
            "PASSED",
            "FAILED",
            1,
            True,
            (CollectionIssue("target overall status FAILED", result=observations[1].result),),
        ),
    )
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs",
        lambda *_a, **_k: CollectedOutputs(
            observations,
            observations,
            coverage,
            (CollectionIssue("target overall status FAILED", target="//ui:visual"),),
            False,
        ),
    )
    tests = collect_visual_tests(["invocation"], tmp_path / "tests", repository="owner/repo")
    assert len(tests[0].assets) == 1
    assert len(tests[0].assets[0].variants) == 2
    assert tests[0].assets[0].checkpoint == "expanded"
    assert any("successfully" in issue.message for issue in tests[0].issues)


def test_failed_shards_are_grouped_and_linked_in_comment_and_gallery(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    invocation = "d1fafe09-e2cf-5409-8fbc-7ab0308820c4"
    configuration_one = "abcdef01" + "1" * 56
    configuration_two = "abcdef01" + "2" * 56
    message = "terminal attempt has no confirmed successful result (status=FAILED)"
    results = []
    for shard in (1, 2, 3, 5, 10, 11):
        result = ResultKey(invocation, "//ui:visual", configuration_one, 1, shard, 1)
        results.append(
            ResultCoverage(
                result,
                "FAILED",
                "FAILED",
                1,
                False,
                (CollectionIssue(message, result=result), CollectionIssue("bad <script>", result=result)),
            )
        )
    second_invocation = "d1fafe09-extra"
    second_result = ResultKey(second_invocation, "//ui:visual", configuration_two, 1, 1, 1)
    results.append(
        ResultCoverage(
            second_result, "FAILED", "FAILED", 1, False, (CollectionIssue("another failure", result=second_result),)
        )
    )
    results_tuple = tuple(results)
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs",
        lambda *_a, **_k: CollectedOutputs((), (), results_tuple, (), False),
    )
    tests = collect_visual_tests([invocation], tmp_path / "downloads", repository="owner/repo")
    bundle = build_bundle(tests, tmp_path / "site", commit_sha="b" * 40, repository="owner/repo", base_sha="a" * 40)
    test = ReviewBundleMetadata.model_validate_json((bundle.directory / "metadata.json").read_text()).tests[0]
    comment = success_comment_body(
        repository="owner/repo", commit_sha="b" * 40, url="https://visuals/", review_tests=[test], base_sha="a" * 40
    )
    page = (bundle.directory / "tests" / test.slug / "index.html").read_text()
    for rendered in (comment, page):
        assert rendered.count(message) == 1
        assert "shards 1-3, 5, 10-11" in rendered
        assert f'href="https://app.buildbuddy.io/invocation/{invocation}"' in rendered
        assert f">BuildBuddy {invocation[:11]}</a>" in rendered
        assert (
            f'href="https://app.buildbuddy.io/invocation/{second_invocation}">BuildBuddy {second_invocation[:11]}</a>'
            in rendered
        )
        assert "config abcdef011" in rendered
        assert "config abcdef012" in rendered
        assert "another failure" in rendered
        assert "bad &lt;script&gt;" in rendered
        assert "bad <script>" not in rendered
        assert "ResultKey(" not in rendered
        assert configuration_one not in rendered
        assert configuration_two not in rendered
    assert not test.baseline_eligible


def test_cross_shard_issue_keeps_output_identity_and_source_shards(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    invocation = "d1fafe09-e2cf-5409-8fbc-7ab0308820c4"
    first = ResultKey(invocation, "//ui:visual", "config-a", 1, 1, 1)
    second = ResultKey(invocation, "//ui:visual", "config-a", 1, 2, 1)
    output = OutputKey("owner/repo", "//ui:visual", "dialog/mobile", "expanded", "screenshot")
    issue = CollectionIssue(
        "output identity also claimed across shards", result=second, related_results=(first,), output=output
    )
    coverage = ResultCoverage(second, "PASSED", "PASSED", 1, False, (issue,))
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs", lambda *_a, **_k: CollectedOutputs((), (), (coverage,), (), False)
    )

    test = collect_visual_tests([invocation], tmp_path / "downloads", repository="owner/repo")[0]

    assert len(test.issues) == 1
    assert test.issues[0].message == (
        "output identity also claimed across shards: case 'dialog/mobile', checkpoint 'expanded', role 'screenshot'"
    )
    assert test.issues[0].source is not None
    assert test.issues[0].source.shards == [1, 2]
    assert "OutputKey(" not in test.issues[0].message


def test_duplicate_output_issue_keeps_record_filename_in_publisher(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    result = ResultKey("invocation", "//ui:visual", "config-a", 1, 1, 1)
    output = OutputKey("owner/repo", "//ui:visual", "dialog/mobile", "expanded", "screenshot")
    issue = CollectionIssue(
        "duplicate output identity",
        result=result,
        output=output,
        record="test.outputs/test-outputs/records/duplicate.json",
    )
    coverage = ResultCoverage(result, "PASSED", "PASSED", 2, False, (issue,))
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs", lambda *_a, **_k: CollectedOutputs((), (), (coverage,), (), False)
    )

    test = collect_visual_tests(["invocation"], tmp_path / "downloads", repository="owner/repo")[0]

    assert [entry.message for entry in test.issues] == [
        "duplicate output identity: case 'dialog/mobile', checkpoint 'expanded', role 'screenshot', "
        "record 'test.outputs/test-outputs/records/duplicate.json'"
    ]


def test_unstable_variant_provenance_groups_shards_and_uses_distinguishable_links(tmp_path: Path) -> None:
    image_one = png(tmp_path / "first.png", (10, 20, 30, 255))
    image_two = png(tmp_path / "second.png", (40, 50, 60, 255))
    image_three = png(tmp_path / "third.png", (70, 80, 90, 255))
    image_four = png(tmp_path / "fourth.png", (100, 110, 120, 255))
    invocation_one = "d1fafe09"
    invocation_two = "d1fafe09-2222-2222-2222-222222222222"
    invocation_three = "d1fafe09-extra-long"
    invocation_four = "d1fafe09-other-long"
    invocation_five = "d1fafe09-issue-long"
    configuration_one = "abcdef01" + "1" * 56
    configuration_two = "abcdef01" + "2" * 56
    configuration_three = "abcdef01" + "3" * 56
    configuration_four = "abcdef01" + "4" * 56
    configuration_five = "abcdef01" + "5" * 56

    def result(invocation: str, configuration: str, run: int, shard: int, attempt: int) -> ReviewResult:
        return ReviewResult(
            invocation=invocation, configuration=configuration, run=run, shard=shard, attempt=attempt, status="PASSED"
        )

    label = "//example:visuals"
    test = CollectedVisualTest(
        label,
        target_slug(label, repository="owner/repo"),
        "Visual states",
        [
            CollectedAsset(
                "ui/test_visual.py::test_dialog",
                None,
                "screenshot",
                "Dialog",
                [
                    CollectedVariant(
                        image_one,
                        hashlib.sha256(image_one.read_bytes()).hexdigest(),
                        [result(invocation_one, configuration_one, 2, shard, 1) for shard in (1, 2, 3)],
                    ),
                    CollectedVariant(
                        image_two,
                        hashlib.sha256(image_two.read_bytes()).hexdigest(),
                        [result(invocation_two, configuration_two, 3, 1, 2)],
                    ),
                ],
            ),
            CollectedAsset(
                "ui/test_visual.py::test_menu",
                None,
                "screenshot",
                "Menu",
                [
                    CollectedVariant(
                        image_three,
                        hashlib.sha256(image_three.read_bytes()).hexdigest(),
                        [result(invocation_three, configuration_three, 4, 2, 1)],
                    ),
                    CollectedVariant(
                        image_four,
                        hashlib.sha256(image_four.read_bytes()).hexdigest(),
                        [result(invocation_four, configuration_four, 4, 3, 1)],
                    ),
                ],
            ),
        ],
        configuration_one,
        [
            ReviewIssue(
                message="related <invocation>",
                source=ReviewIssueSource(
                    invocation=invocation_five, configuration=configuration_five, run=5, shards=[2], attempt=1
                ),
            )
        ],
    )
    base_sha = "a" * 40
    bundle = build_bundle([test], tmp_path / "site", commit_sha="b" * 40, repository="owner/repo", base_sha=base_sha)
    metadata = ReviewBundleMetadata.model_validate_json((bundle.directory / "metadata.json").read_text())
    page = (bundle.directory / "tests" / test.slug / "index.html").read_text()
    comment = success_comment_body(
        repository="owner/repo",
        commit_sha="b" * 40,
        url="https://visuals/commits/head/",
        review_tests=metadata.tests,
        base_sha=base_sha,
    )

    for rendered in (page, comment):
        assert "related &lt;invocation&gt;" in rendered
        assert "related <invocation>" not in rendered
        assert "run 2 · shards 1-3 · attempt 1 · config abcdef011" in rendered
        assert "run 3 · shard 1 · attempt 2 · config abcdef012" in rendered
        assert "run 4 · shard 2 · attempt 1 · config abcdef013" in rendered
        assert "run 4 · shard 3 · attempt 1 · config abcdef014" in rendered
        assert "shard 2 · run 5 · attempt 1 · config abcdef015" in rendered
        assert (
            f'href="https://app.buildbuddy.io/invocation/{invocation_one}">BuildBuddy {invocation_one}</a>' in rendered
        )
        assert (
            f'href="https://app.buildbuddy.io/invocation/{invocation_two}">BuildBuddy {invocation_two[:10]}</a>'
            in rendered
        )
        assert (
            f'href="https://app.buildbuddy.io/invocation/{invocation_three}">BuildBuddy {invocation_three[:10]}</a>'
            in rendered
        )
        assert (
            f'href="https://app.buildbuddy.io/invocation/{invocation_four}">BuildBuddy {invocation_four[:10]}</a>'
            in rendered
        )
        assert (
            f'href="https://app.buildbuddy.io/invocation/{invocation_five}">BuildBuddy {invocation_five[:10]}</a>'
            in rendered
        )
        assert configuration_one not in rendered
        assert configuration_two not in rendered
        assert configuration_three not in rendered
        assert configuration_four not in rendered
        assert configuration_five not in rendered
        assert rendered.count("shards 1-3") == 1


def test_fallback_target_title_is_not_repeated_in_gallery_or_comment(tmp_path: Path) -> None:
    label = "//example:visuals"
    source = single_asset_test(tmp_path / "source", label=label, repository="owner/repo")
    source = CollectedVisualTest(source.target_label, source.slug, label, source.assets, source.configuration, [])
    base_sha = "a" * 40
    bundle = build_bundle([source], tmp_path / "site", commit_sha="b" * 40, repository="owner/repo", base_sha=base_sha)
    metadata = ReviewBundleMetadata.model_validate_json((bundle.directory / "metadata.json").read_text())
    index = (bundle.directory / "index.html").read_text()
    page = (bundle.directory / "tests" / source.slug / "index.html").read_text()
    asset = metadata.tests[0].assets[0].model_copy(update={"classification": "new"})
    comment_test = metadata.tests[0].model_copy(update={"assets": [asset]})
    comment = success_comment_body(
        repository="owner/repo",
        commit_sha="b" * 40,
        url="https://visuals/commits/head/",
        review_tests=[comment_test],
        base_sha=base_sha,
        ci_details_url="https://github.test/runs/123",
    )
    target_summary = comment.split("<summary>", 1)[1].split("</summary>", 1)[0]
    detail_header = page.split("<header>", 1)[1].split("</header>", 1)[0]
    index_summary = index.split("<p>", 1)[1].split("</p>", 1)[0]

    assert f'<h2><a href="tests/{source.slug}/index.html"><code>{label}</code></a></h2>' in index
    assert index_summary.lstrip().startswith("0 modified")
    assert detail_header.count(label) == 1
    assert target_summary.count(label) == 1
    assert target_summary.count("<a ") == 2
    assert (
        f'<a href="https://visuals/commits/head/tests/{source.slug}/index.html"><code>{label}</code></a>'
        in target_summary
    )
    assert ">request rerun</a>" in target_summary


def test_retry_notice_does_not_reclassify_an_issue_by_its_text(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    result_key = ResultKey("invocation", "//ui:visual", "cfg", 1, 1, 1)
    result = ResultCoverage(
        result_key,
        "FAILED",
        "FLAKY",
        1,
        False,
        (CollectionIssue("superseded by retry", result=result_key),),
        retried_by=2,
    )
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs", lambda *_a, **_k: CollectedOutputs((), (), (result,), (), False)
    )
    test = collect_visual_tests(["invocation"], tmp_path / "downloads", repository="owner/repo")[0]
    assert [issue.message for issue in test.issues] == ["superseded by retry"]
    assert [notice.message for notice in test.notices] == ["superseded by attempt 2"]


def test_collection_rejects_ambiguous_configurations(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    observations = tuple(
        output_observation(
            body,
            key=OutputKey("owner/repo", "//ui:visual", "a/test_visual.py::test_same", None, "screenshot"),
            result=ResultKey("invocation", "//ui:visual", configuration, 1, 1, 1),
        )
        for configuration, body in (("cfg", b"one"), ("other", b"two"))
    )
    coverage = tuple(ResultCoverage(item.result, "PASSED", "PASSED", 1, True, ()) for item in observations)
    monkeypatch.setattr(
        "devinfra.pr_visuals.bundle.collect_outputs",
        lambda *_a, **_k: CollectedOutputs(observations, observations, coverage, (), True),
    )
    tests = collect_visual_tests(["invocation"], tmp_path / "tests", repository="owner/repo")
    assert tests[0].configuration is None
    assert any("configurations" in issue.message for issue in tests[0].issues)


def test_produced_outputs_survive_collection_and_content_addressed_publication(tmp_path: Path) -> None:
    image = png(tmp_path / "source.png").read_bytes()
    failed_image = png(tmp_path / "failed.png", color=(255, 0, 0, 255)).read_bytes()
    artifacts: dict[str, list[BuildBuddyArtifact]] = {}
    blobs: dict[str, bytes] = {}
    filenames: dict[tuple[str, str | None], str] = {}
    specs = [
        ("first", 1, 1, "FAILED"),
        ("first", 1, 2, "PASSED"),
        ("first", 2, 1, "PASSED"),
        ("second", 1, 1, "PASSED"),
        ("second", 2, 1, "PASSED"),
    ]
    for invocation, shard, attempt, status in specs:
        root = tmp_path / "produced" / invocation / str(shard) / str(attempt)
        case_id = "dialog/mobile" if shard == 1 else "dialog/desktop"
        outputs = BoundTestOutputs(output_dir=root, case_id=case_id)
        for checkpoint in [None, "expanded"] if shard == 1 else [None]:
            payload = outputs.publish(
                checkpoint=checkpoint,
                role="screenshot",
                data=failed_image if status == "FAILED" else image,
                suffix="png",
                title="Dialog states",
            )
            filenames[case_id, checkpoint] = payload.name
        outputs.publish(role="trace", data=b"diagnostics", suffix="zip")
        result = ResultKey(invocation, "//ui:visual", "config-a", 1, shard, attempt)
        summary = BESTestSummary(
            overallStatus="FLAKY" if invocation == "first" else "PASSED",
            runCount=1,
            shardCount=2,
            attemptCount=2 if invocation == "first" else 1,
            totalRunCount=3 if invocation == "first" else 2,
        )
        for path in sorted((root / "test-outputs").rglob("*")):
            if not path.is_file() or ".locks" in path.parts:
                continue
            blob = Blob(path.read_bytes())
            blobs[blob.uri] = blob.contents
            artifacts.setdefault(invocation, []).append(
                result_artifact(
                    "test.outputs/" + path.relative_to(root).as_posix(),
                    blob.uri,
                    result=result,
                    summary=summary,
                    status=status,
                )
            )

    run = FakeArtifactRunner(blobs, artifacts)

    tests = collect_visual_tests(["first", "second"], tmp_path / "downloaded", repository="owner/repo", run=run)
    materialize_visual_tests(
        tests,
        required_pixel_digests={
            variant.sha256 for test in tests for asset in test.assets for variant in asset.variants
        },
        run=run,
    )
    bundle = build_bundle(
        tests,
        tmp_path / "site",
        commit_sha="a" * 40,
        repository="owner/repo",
        base_sha="b" * 40,
        baseline_source=FakeBaselineSource({}),
    )
    review = ReviewBundleMetadata.model_validate_json((bundle.directory / "metadata.json").read_bytes()).tests[0]
    assert review.baseline_eligible
    assert not review.issues
    assert review.notices
    assert len(review.assets) == len(filenames)
    assert len({asset.path for asset in review.assets}) == len(filenames)
    assert {(asset.case_id, asset.checkpoint): asset.path for asset in review.assets} == filenames
    assert all(asset.classification == "new" for asset in review.assets)
    for asset in review.assets:
        assert len(asset.variants) == 1
        variant = asset.variants[0]
        assert {(result.invocation, result.shard, result.attempt) for result in variant.results} == {
            ("first", 1 if asset.case_id == "dialog/mobile" else 2, 2 if asset.case_id == "dialog/mobile" else 1),
            ("second", 1 if asset.case_id == "dialog/mobile" else 2, 1),
        }
        assert (tmp_path / "site" / "assets" / f"{variant.sha256}.png").read_bytes() == image
    downloaded = {entry["uri"] for manifest in run.manifests for entry in manifest}
    assert Blob(image).uri in downloaded
    assert Blob(failed_image).uri not in downloaded
    assert Blob(b"diagnostics").uri not in downloaded
    assert len(list((tmp_path / "site" / "assets").iterdir())) == 1


def test_list_ci_failures_is_best_effort_and_deduplicates_labels() -> None:
    def fake_run(command: list[str | Path], **_kwargs: object) -> subprocess.CompletedProcess[str]:
        if command[2] == "missing":
            return subprocess.CompletedProcess(command, 1, "", "not found")
        if command[2] == "malformed":
            return subprocess.CompletedProcess(command, 0, '{"targetGroups": 17}', "")
        return subprocess.CompletedProcess(
            command,
            0,
            json.dumps(
                {
                    "targetGroups": [
                        {"targets": 17},
                        {
                            "targets": [
                                {"metadata": {"label": "//z:test"}, "status": "FAILED"},
                                {"metadata": {"label": "//a:test"}, "status": "FAILED"},
                                {"metadata": {"label": "//ok:test"}, "status": "PASSED"},
                            ]
                        },
                    ]
                }
            ),
            "",
        )

    assert list_ci_failures(["missing", "malformed", "invocation", "invocation"], run=fake_run) == [
        "//a:test",
        "//z:test",
    ]


if __name__ == "__main__":
    pytest_bazel.main()
