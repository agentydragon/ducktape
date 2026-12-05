import base64
import dataclasses
import hashlib
import io
import json
import zipfile
from pathlib import Path
from types import SimpleNamespace
from typing import cast

import httpx
import pytest
import pytest_bazel
from github.GithubException import UnknownObjectException

from devinfra.buildbuddy.ci.bes import Invocation, TestSummary
from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.ci import pin_publication, sync_pins
from devinfra.ci.artifacts import Artifact, Pin, Sources, release_asset_url
from devinfra.ci.pin_publication import Configuration
from devinfra.ci.pin_publication_test_support import SOURCE, normal, output, release as release_row, run
from devinfra.ci.plan_releases import content_hash
from devinfra.ci.release_assets import load_releases
from devinfra.ci.release_content_hash import content_tag
from devinfra.ci.sync_pins import missing_wheel_imports

BUILD = str(invocation_id(run_id="200", attempt="1", role="build"))
TEST = str(invocation_id(run_id="200", attempt="1", role="test"))
ARTIFACT_TARGETS = Path("devinfra/ci/artifact_targets.json")
SKILLS_REGISTRY = Path("skills/skills_registry.json")


def _wheel(files: dict[str, str]) -> bytes:
    result = io.BytesIO()
    with zipfile.ZipFile(result, "w") as archive:
        for path, text in files.items():
            archive.writestr(path, text)
    return result.getvalue()


@pytest.mark.parametrize(
    ("util_files", "hook_source", "expected"),
    [
        ({"util/otel.py": ""}, "from util.otel import JsonlSpanExporter", []),
        ({"util/otel/__init__.py": ""}, "from util.otel import JsonlSpanExporter", []),
        ({}, "from util.otel import JsonlSpanExporter", ["ducktape-git-hooks imports util.otel"]),
        ({}, "from util import otel", ["ducktape-git-hooks imports util.otel"]),
        ({}, "import logging", []),
    ],
)
def test_util_pin_waits_for_released_wheel_consumers(
    util_files: dict[str, str], hook_source: str, expected: list[str]
) -> None:
    hooks = _wheel({"devinfra/precommit/git_hook.py": hook_source})
    assert missing_wheel_imports(_wheel(util_files), hooks) == expected


@pytest.mark.parametrize(
    ("new_util", "new_hooks", "util_has_otel", "hooks_import_otel", "hooks_available", "advance"),
    [
        (True, False, False, True, True, False),  # Existing hooks block removal of util.otel.
        (False, True, False, True, True, False),  # New hooks cannot add an unavailable import.
        (True, True, True, True, True, True),  # Both pins advance when the proposed pair is compatible.
        (True, True, False, False, True, True),  # A migrated hooks wheel allows util.otel removal.
        (True, False, True, False, False, False),  # Missing hooks wheel blocks the util update.
    ],
)
def test_pin_sync_never_publishes_incompatible_wheel_set(
    monkeypatch: pytest.MonkeyPatch,
    tmp_path: Path,
    new_util: bool,
    new_hooks: bool,
    util_has_otel: bool,
    hooks_import_otel: bool,
    hooks_available: bool,
    advance: bool,
) -> None:
    # Hooks precede util in the real artifact inventory.
    filenames = {name: f"{name}.whl" for name in ("ducktape-git-hooks", "ducktape-util", "unrelated")}

    def release(name: str, revision: str) -> SimpleNamespace:
        digest = revision * 12
        return SimpleNamespace(
            tag_name=f"release/{name}/sha256-{digest}",
            created_at=int(revision),
            draft=False,
            prerelease=False,
            target_commitish=revision,
        )

    old_util = release("ducktape-util", "1")
    old_hooks = release("ducktape-git-hooks", "1")
    latest_util = release("ducktape-util", "2") if new_util else old_util
    latest_hooks = release("ducktape-git-hooks", "2") if new_hooks else old_hooks
    old_unrelated = release("unrelated", "1")
    latest_unrelated = release("unrelated", "2")
    # Missing exact-source evidence for hooks must still check the currently pinned wheel.
    selected = {"ducktape-util": latest_util, "unrelated": latest_unrelated}
    if new_hooks:
        selected["ducktape-git-hooks"] = latest_hooks
    _configure(monkeypatch, tmp_path, filenames, selected)
    monkeypatch.setattr(
        sync_pins, "desired_tags", lambda *_args, **_kwargs: {name: r.tag_name for name, r in selected.items()}
    )

    def url(release: SimpleNamespace, name: str) -> str:
        return release_asset_url(release.tag_name, filenames[name])

    source = tmp_path / "pins.json"
    source.write_text(
        Sources(
            pins={
                "ducktape-util": Pin(url=url(old_util, "ducktape-util"), sha256=HASH),
                **(
                    {"ducktape-git-hooks": Pin(url=url(old_hooks, "ducktape-git-hooks"), sha256=HASH)}
                    if hooks_available
                    else {}
                ),
                "unrelated": Pin(url=url(old_unrelated, "unrelated"), sha256=HASH),
            }
        ).model_dump_json()
    )
    monkeypatch.setattr(sync_pins, "sources_path", lambda: source)
    wheels = {
        url(latest_util, "ducktape-util"): _wheel({"util/otel.py": ""} if util_has_otel else {}),
        url(latest_hooks, "ducktape-git-hooks"): _wheel(
            {"devinfra/precommit/git_hook.py": "from util.otel import JsonlSpanExporter" if hooks_import_otel else ""}
        ),
    }
    monkeypatch.setattr(sync_pins, "download_wheel", lambda url: wheels[url])

    sync_pins.main(["--source-commit", SOURCE])

    pins = Sources.model_validate_json(source.read_text()).pins
    assert pins["ducktape-util"].url == url(latest_util if advance else old_util, "ducktape-util")
    if hooks_available:
        assert pins["ducktape-git-hooks"].url == url(latest_hooks if advance else old_hooks, "ducktape-git-hooks")
    else:
        assert "ducktape-git-hooks" not in pins
    assert pins["unrelated"].url == url(latest_unrelated, "unrelated")


HASH = base64.b64encode(hashlib.sha256(b"stamped asset").digest()).decode()


def _configure(monkeypatch, tmp_path, filenames, selected):
    jobs = [SimpleNamespace(name="bazel-ci / Test & Build", status="completed", conclusion="success", run_attempt=1)]
    current = run(jobs=lambda **_: jobs)
    test_invocations: dict[str, Invocation] = {}
    test_reads: list[str] = []
    repo = SimpleNamespace(
        get_branch=lambda _: SimpleNamespace(commit=SimpleNamespace(sha=SOURCE)),
        get_workflow=lambda _: SimpleNamespace(get_runs=lambda **_: [current]),
        get_release=lambda tag: next(r for r in selected.values() if r.tag_name == tag),
        get_commit=lambda _: SimpleNamespace(commit=SimpleNamespace(message="ordinary commit"), parents=[]),
        test_invocations=test_invocations,
        test_reads=test_reads,
    )

    def read_test(identifier: str, *, timeout: float) -> Invocation:
        test_reads.append(identifier)
        return test_invocations[identifier]

    monkeypatch.setattr(pin_publication.bes, "read", read_test)
    for name, published in selected.items():
        published.raw_data = {
            "assets": [{"name": filenames[name], "digest": "sha256:" + hashlib.sha256(b"stamped asset").hexdigest()}]
        }
    monkeypatch.setattr(sync_pins, "Github", lambda **_: SimpleNamespace(get_repo=lambda _: repo))
    repo.configuration = Configuration(
        [release_row(name, filenames=filename) for name, filename in filenames.items()],
        [Artifact(pkg=name, filename=filename) for name, filename in filenames.items()],
        "registry/image@sha256:" + "a" * 64,
    )
    monkeypatch.setattr(sync_pins, "source_configuration", lambda _repo, _source: repo.configuration)
    monkeypatch.setattr(sync_pins, "url_sha256", lambda _: HASH)
    monkeypatch.setattr(sync_pins, "read_build", {BUILD: normal()}.get)
    monkeypatch.setattr(sync_pins, "sources_path", lambda: tmp_path / "pins.json")
    monkeypatch.setenv("GH_TOKEN", "test-token")
    monkeypatch.setenv("GITHUB_OUTPUT", str(tmp_path / "github-output"))
    return repo, current


def test_registered_skill_frontmatter_failure_holds_only_its_pin(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    registry = json.loads(SKILLS_REGISTRY.read_text())
    skills = [skill for skill in registry["skills"] if skill.get("nix", True)]
    releases_by_pkg = {
        release.pkg: release for release in load_releases(ARTIFACT_TARGETS, SKILLS_REGISTRY) if release.tests
    }
    selected_skills = [releases_by_pkg[skill["pkg"]] for skill in skills[:2]]
    assert len(selected_skills) == 2
    filenames = {release.pkg: release.assets[0][1] for release in selected_skills}
    selected = {
        release.pkg: SimpleNamespace(
            tag_name=content_tag(release.pkg, "a" * 64),
            target_commitish="feature-origin",
            draft=False,
            prerelease=False,
        )
        for release in selected_skills
    }
    repo, _ = _configure(monkeypatch, tmp_path, filenames, selected)
    get_release = repo.get_release
    lookups: list[str] = []

    def lookup(tag: str) -> SimpleNamespace:
        lookups.append(tag)
        return cast(SimpleNamespace, get_release(tag))

    repo.get_release = lookup
    repo.configuration = Configuration(
        releases=selected_skills,
        artifacts=[Artifact(pkg=release.pkg, filename=filenames[release.pkg]) for release in selected_skills],
        rbe_image="registry/image@sha256:" + "a" * 64,
    )

    build = dataclasses.replace(
        normal([output(target, filename) for release in selected_skills for target, filename in release.assets]),
        successful=False,
    )
    monkeypatch.setattr(sync_pins, "read_build", {BUILD: build}.get)
    assert build.explicit_cmd_line is not None
    repo.test_invocations[TEST] = dataclasses.replace(
        build,
        outputs=[],
        invocation_id=TEST,
        command="test",
        explicit_cmd_line=(*build.explicit_cmd_line[:-1], f"--invocation_id={TEST}", "//..."),
        exit_code_name="TESTS_FAILED",
        test_summaries=[TestSummary(label=selected_skills[0].tests, configuration_id="cfg", status="FAILED")],
    )
    source = tmp_path / "pins.json"
    old = {
        name: Pin(url=release_asset_url(content_tag(name, "b" * 64), filename), sha256=HASH)
        for name, filename in filenames.items()
    }
    source.write_text(Sources(pins=old).model_dump_json())

    sync_pins.main(["--source-commit", SOURCE])

    pins = Sources.model_validate_json(source.read_text()).pins
    failed, unrelated = selected_skills
    assert pins[failed.pkg].url == old[failed.pkg].url
    assert pins[unrelated.pkg].url == release_asset_url(selected[unrelated.pkg].tag_name, filenames[unrelated.pkg])
    assert repo.test_reads == [TEST]
    assert lookups == [selected[unrelated.pkg].tag_name]


@pytest.mark.parametrize(
    ("selector", "label", "test_state", "hold"),
    [
        ("//pkg:test", "//pkg:test", "FAILED", True),
        ("//pkg/...", "//pkg:test", "TIMEOUT", True),
        ("//other/... //pkg/...", "//pkg/sub:test", "FAILED_TO_BUILD", True),
        ("//pkg/...", "//pkg_extra:test", "FAILED", False),
        ("//pkg/...", "@@external//pkg:test", "FAILED", False),
        ("@@//pkg/...", "@//pkg:test", "FAILED", True),
        ("@external//pkg/...", "@external//pkg/sub:test", "FAILED", True),
        ("@external//pkg/...", "@@external//pkg/sub:test", "FAILED", False),
        ("//pkg/... //other:all", "//pkg:test", "FAILED", False),
        ("//pkg/...", "//pkg:test", "REMOTE_FAILURE", False),
        ("//pkg/...", "//pkg:test", "conflicting", False),
        ("//pkg/...", "//pkg:test", "missing configuration", False),
        ("//pkg/...", "//pkg:test", "missing", False),
        ("//pkg/...", "//pkg:test", "wrong source", False),
        ("//pkg/...", "//pkg:test", "wrong options", False),
        ("//pkg/...", "//pkg:test", "unfinished", False),
        ("//pkg/...", "//pkg:test", "inconsistent success", False),
        ("//pkg/... -//pkg:test", "//pkg:test", "FAILED", False),
        ("//pkg/...", "//pkg:test", "cache retry failed", True),
        ("//pkg/...", "//pkg:test", "cache retry passed", False),
        ("//pkg/...", "//pkg:test", "cache retry missing", False),
        ("//pkg/...", "//pkg:test", "passed", False),
        ("//pkg/...", "//pkg:test", "failed without summaries", False),
    ],
)
def test_existing_release_promotion_uses_only_confirmed_test_failures_from_the_selected_job(
    monkeypatch: pytest.MonkeyPatch,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    selector: str,
    label: str,
    test_state: str,
    hold: bool,
) -> None:
    names = {"bbr": "bbr.whl", "other": "other.whl"}
    published = {
        name: SimpleNamespace(
            tag_name=content_tag(name, "a" * 64), target_commitish="feature-origin", draft=False, prerelease=False
        )
        for name in names
    }
    repo, selected = _configure(monkeypatch, tmp_path, names, published)
    # The pending tip uses an ancestor's completed push. A partial rerun carries
    # the ancestor's attempt-1 Bazel job while replacing other jobs in attempt 2.
    tip = "3" * 40
    pending = run(tip, 201, status="queued")
    selected.run_attempt = 2
    selected.conclusion = "failure"
    selected.jobs()[0].conclusion = "failure"
    repo.get_branch = lambda _: SimpleNamespace(commit=SimpleNamespace(sha=tip))
    repo.get_workflow = lambda _: SimpleNamespace(
        get_runs=lambda **kwargs: [pending] if kwargs["head_sha"] == tip else [selected]
    )
    repo.get_commit = lambda _: SimpleNamespace(
        commit=SimpleNamespace(message="ordinary source"), parents=[SimpleNamespace(sha=SOURCE)]
    )
    monkeypatch.setenv("GITHUB_SHA", tip)
    monkeypatch.setenv("GITHUB_RUN_ID", "300")
    monkeypatch.setenv("GITHUB_RUN_ATTEMPT", "4")
    monkeypatch.setenv("GITHUB_EVENT_NAME", "schedule")
    lookups: list[str] = []

    def lookup(tag: str) -> SimpleNamespace:
        lookups.append(tag)
        return next(r for r in published.values() if r.tag_name == tag)

    repo.get_release = lookup
    repo.configuration = dataclasses.replace(
        repo.configuration,
        releases=[
            dataclasses.replace(
                release_row(name, targets=f"//pkg:{name}", filenames=filename),
                tests=selector if name == "bbr" else "//unrelated/...",
            )
            for name, filename in names.items()
        ],
    )
    build = dataclasses.replace(
        normal([output(f"//pkg:{name}", filename) for name, filename in names.items()]), successful=False
    )
    monkeypatch.setattr(sync_pins, "read_build", {BUILD: build}.get)
    status = test_state if test_state in {"FAILED", "TIMEOUT", "FAILED_TO_BUILD", "REMOTE_FAILURE"} else "FAILED"
    summary = TestSummary(label=label, configuration_id="cfg", status=status)
    assert build.explicit_cmd_line is not None
    test = dataclasses.replace(
        build,
        outputs=[],
        invocation_id=TEST,
        command="test",
        explicit_cmd_line=(*build.explicit_cmd_line[:-1], f"--invocation_id={TEST}", "//..."),
        exit_code_name="TESTS_FAILED",
        test_summaries=[summary],
    )
    if test_state == "conflicting":
        test = dataclasses.replace(test, test_summaries=[summary, dataclasses.replace(summary, status="PASSED")])
    elif test_state == "passed":
        test = dataclasses.replace(
            test,
            successful=True,
            exit_code_name="SUCCESS",
            test_summaries=[dataclasses.replace(summary, status="PASSED")],
        )
    elif test_state == "failed without summaries":
        test = dataclasses.replace(test, test_summaries=[])
    elif test_state == "missing configuration":
        test = dataclasses.replace(test, test_summaries=[dataclasses.replace(summary, configuration_id="")])
    elif test_state == "wrong source":
        test = dataclasses.replace(test, commit_sha=tip)
    elif test_state == "wrong options":
        test = dataclasses.replace(test, explicit_cmd_line=("--config=local",))
    elif test_state == "unfinished":
        test = dataclasses.replace(test, finished=False)
    elif test_state == "inconsistent success":
        test = dataclasses.replace(test, successful=True, exit_code_name="SUCCESS")
    elif test_state.startswith("cache retry"):
        test = dataclasses.replace(test, parent_invocation_id="runner", exit_code_name="REMOTE_CACHE_EVICTED")
        repo.test_invocations["runner"] = Invocation(
            outputs=[], invocation_id="runner", finished=True, child_invocation_ids=(TEST, "retry")
        )
        if test_state != "cache retry missing":
            passed = test_state == "cache retry passed"
            repo.test_invocations["retry"] = dataclasses.replace(
                test,
                invocation_id="retry",
                exit_code_name="SUCCESS" if passed else "TESTS_FAILED",
                successful=passed,
                test_summaries=[dataclasses.replace(summary, status="PASSED")] if passed else [summary],
            )
    if test_state != "missing":
        repo.test_invocations[TEST] = test
    source = tmp_path / "pins.json"
    old = {
        name: Pin(url=release_asset_url(content_tag(name, "b" * 64), file), sha256=HASH) for name, file in names.items()
    }
    source.write_text(Sources(pins=old).model_dump_json())

    sync_pins.main(["--source-commit", tip])

    captured = capsys.readouterr()

    pins = Sources.model_validate_json(source.read_text()).pins
    assert pins["bbr"].url == (old["bbr"].url if hold else release_asset_url(published["bbr"].tag_name, names["bbr"]))
    assert pins["other"].url == release_asset_url(published["other"].tag_name, names["other"])
    assert lookups == ([published["other"].tag_name] if hold else [published[name].tag_name for name in names])
    assert repo.test_reads == ([TEST, "runner", "retry"] if test_state.startswith("cache retry") else [TEST])
    evidence_status = (
        "unknown"
        if test_state in {"missing", "wrong source", "wrong options", "unfinished", "cache retry missing"}
        else "verified"
    )
    evaluated_groups = 2 if evidence_status == "verified" else 0
    summary_line = next(line for line in captured.out.splitlines() if line.startswith("Pin test gate: "))
    assert summary_line == (
        f"Pin test gate: evidence={evidence_status}, groups_evaluated={evaluated_groups}, groups_held={int(hold)}"
    )
    assert label not in summary_line


def test_pin_sync_reports_test_gate_not_needed_without_eligible_test_groups(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    name = "bbr"
    filename = "bbr.whl"
    published = {
        name: SimpleNamespace(
            tag_name=content_tag(name, "a" * 64), target_commitish="feature-origin", draft=False, prerelease=False
        )
    }
    repo, _ = _configure(monkeypatch, tmp_path, {name: filename}, published)
    repo.configuration = dataclasses.replace(
        repo.configuration, releases=[dataclasses.replace(release_row(name, filenames=filename), tests="")]
    )
    source = tmp_path / "pins.json"
    source.write_text(Sources(pins={name: Pin(url="old", sha256=HASH)}).model_dump_json())

    sync_pins.main(["--source-commit", SOURCE])

    assert repo.test_reads == []
    assert "Pin test gate: evidence=not-needed, groups_evaluated=0, groups_held=0" in capsys.readouterr().out


@pytest.mark.parametrize("overall_success", [True, False])
@pytest.mark.parametrize("run_attempt", [1, 2])
def test_rollback_selects_existing_a_instead_of_newer_b_without_release_job(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, overall_success: bool, run_attempt: int
) -> None:
    a = SimpleNamespace(
        tag_name="release/bbr/sha256-" + "a" * 12, target_commitish="feature-origin", draft=False, prerelease=False
    )
    repo, current = _configure(monkeypatch, tmp_path, {"bbr": "wheel.whl"}, {"bbr": a})
    # No Release bbr job: planner skipped existing A, despite unrelated failure.
    current.conclusion = "failure"
    current.run_attempt = run_attempt  # A partial rerun may carry the successful normal job from attempt 1.
    current.jobs()[0].conclusion = "success" if overall_success else "failure"
    monkeypatch.setattr(sync_pins, "read_build", {BUILD: dataclasses.replace(normal(), successful=overall_success)}.get)
    source = tmp_path / "pins.json"
    source.write_text(
        Sources(
            pins={"bbr": Pin(url=release_asset_url(content_tag("bbr", "b" * 64), "wheel.whl"), sha256=HASH)}
        ).model_dump_json()
    )
    sync_pins.main(["--source-commit", SOURCE])
    result = Sources.model_validate_json(source.read_text())
    assert (
        result.pins["bbr"].url
        == "https://github.com/agentydragon/ducktape/releases/download/release%2Fbbr%2Fsha256-aaaaaaaaaaaa/wheel.whl"
    )
    # The sync commit has a new SHA and its own CI run, but still builds A.
    pin_commit = "3" * 40
    pin_run = run(
        source=pin_commit,
        identity=201,
        jobs=lambda **_: [
            SimpleNamespace(name="bazel-ci / Test & Build", status="completed", conclusion="success", run_attempt=1)
        ],
    )
    repo.get_branch = lambda _: SimpleNamespace(commit=SimpleNamespace(sha=pin_commit))
    repo.get_workflow = lambda _: SimpleNamespace(get_runs=lambda **_: [pin_run])
    identity = str(invocation_id(run_id="201", attempt="1", role="build"))
    monkeypatch.setattr(sync_pins, "read_build", {identity: dataclasses.replace(normal(), commit_sha=pin_commit)}.get)
    before = source.stat().st_mtime_ns
    (tmp_path / "github-output").unlink()
    sync_pins.main(["--source-commit", pin_commit])
    assert source.stat().st_mtime_ns == before
    assert not (tmp_path / "github-output").exists()
    # A late older-source B run can never become eligible for this checkout.
    repo.get_workflow = lambda _: SimpleNamespace(get_runs=lambda **_: [run(source="1" * 40, identity=999)])
    sync_pins.main(["--source-commit", pin_commit])
    assert source.stat().st_mtime_ns == before


@pytest.mark.parametrize("change", ["removed", "renamed", "build-config"])
def test_pending_head_repins_compatible_release_from_completed_ancestor(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, change: str
) -> None:
    names = {"bbr": "bbr.whl", "other": "other.whl"}
    published = {
        name: SimpleNamespace(tag_name=content_tag(name, "a" * 64), draft=False, prerelease=False) for name in names
    }
    repo, eligible = _configure(monkeypatch, tmp_path, names, published)
    tip = "3" * 40
    pending = run(tip, 201, status="queued")
    repo.get_branch = lambda _: SimpleNamespace(commit=SimpleNamespace(sha=tip))
    repo.get_workflow = lambda _: SimpleNamespace(
        get_runs=lambda **kwargs: [pending] if kwargs["head_sha"] == tip else [eligible]
    )
    repo.get_commit = lambda _: SimpleNamespace(
        commit=SimpleNamespace(message="ordinary source"), parents=[SimpleNamespace(sha=SOURCE)]
    )
    ancestor_config = dataclasses.replace(
        repo.configuration,
        releases=[release_row(name, targets=f"//pkg:{name}", filenames=filename) for name, filename in names.items()],
    )
    checkout_config = dataclasses.replace(
        ancestor_config,
        releases=[
            dataclasses.replace(row, bazel_flags="-c opt") if row.pkg == "other" and change == "build-config" else row
            for row in ancestor_config.releases
            if row.pkg != "other" or change != "removed"
        ],
        artifacts=[
            Artifact(pkg="renamed", filename=artifact.filename, tag_pkg="other")
            if artifact.pkg == "other" and change == "renamed"
            else artifact
            for artifact in ancestor_config.artifacts
        ],
    )
    monkeypatch.setattr(
        sync_pins,
        "source_configuration",
        lambda _repo, source: ancestor_config if source == SOURCE else checkout_config,
    )
    monkeypatch.setattr(
        sync_pins,
        "read_build",
        {BUILD: normal([output(f"//pkg:{name}", filename) for name, filename in names.items()])}.get,
    )
    bbr_pin = Pin(url="old-bbr", sha256=HASH)
    other_pin = Pin(url="old-other", sha256=HASH)
    path = tmp_path / "pins.json"
    path.write_text(Sources(pins={"bbr": bbr_pin, "other": other_pin}).model_dump_json())

    sync_pins.main(["--source-commit", tip])

    assert Sources.model_validate_json(path.read_text()).pins == {
        "bbr": Pin(url=release_asset_url(published["bbr"].tag_name, names["bbr"]), sha256=HASH),
        "other": other_pin,
    }


@pytest.mark.parametrize(
    "failure", ["missing", "draft", "digest", "missing-digest", "unavailable", "pending", "source", "stale"]
)
def test_unavailable_or_unverified_candidate_never_changes_pin(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, capsys: pytest.CaptureFixture[str], failure: str
) -> None:
    a = SimpleNamespace(
        tag_name="release/bbr/sha256-" + "a" * 12, target_commitish="feature-origin", draft=False, prerelease=False
    )
    repo, current = _configure(monkeypatch, tmp_path, {"bbr": "wheel.whl"}, {"bbr": a})
    source = tmp_path / "pins.json"
    original = Sources(pins={"bbr": Pin(url="old", sha256=HASH)}).model_dump_json()
    source.write_text(original)
    if failure == "missing":
        repo.get_release = lambda _: (_ for _ in ()).throw(UnknownObjectException(404))
    elif failure == "draft":
        a.draft = True
    elif failure == "missing-digest":
        del a.raw_data["assets"][0]["digest"]
    elif failure == "digest":
        monkeypatch.setattr(sync_pins, "url_sha256", lambda _: base64.b64encode(b"x" * 32).decode())
    elif failure == "unavailable":
        monkeypatch.setattr(sync_pins, "url_sha256", lambda _: (_ for _ in ()).throw(httpx.ConnectError("unavailable")))
    elif failure == "pending":
        current.status = "in_progress"
    elif failure == "source":
        monkeypatch.setattr(sync_pins, "read_build", lambda _: None)
    elif failure == "stale":
        repo.get_branch = lambda _: SimpleNamespace(commit=SimpleNamespace(sha="new-devel"))
    sync_pins.main(["--source-commit", SOURCE])
    assert source.read_text() == original
    assert not (tmp_path / "github-output").exists()
    if failure == "missing":
        assert f"rerun push CI run 200 for {SOURCE}" in capsys.readouterr().out


@pytest.mark.parametrize("complete", [False, True])
def test_multi_asset_publication_updates_atomically_and_checks_stamped_bytes(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, complete: bool
) -> None:
    published = SimpleNamespace(tag_name="unused", draft=False, prerelease=False)
    repo, _ = _configure(monkeypatch, tmp_path, {"pair": "wheel.whl"}, {"pair": published})
    row = release_row("pair", "//pkg:wheel //pkg:zip", "wheel.whl extension.zip")
    repo.configuration = dataclasses.replace(
        repo.configuration,
        releases=[row],
        artifacts=[
            Artifact(pkg="wheel", filename="wheel.whl", tag_pkg="pair"),
            Artifact(pkg="extension", filename="extension.zip", tag_pkg="pair"),
        ],
    )
    invocation = normal([output(), output("//pkg:zip", "extension.zip", "b" * 64)])
    digest = content_hash(row, invocation.by_label())
    assert digest is not None
    published.tag_name = content_tag("pair", digest)
    published.raw_data = {
        "assets": [{"name": "wheel.whl", "digest": "sha256:" + hashlib.sha256(b"stamped asset").hexdigest()}]
    }
    if complete:
        published.raw_data["assets"].append(
            {"name": "extension.zip", "digest": "sha256:" + hashlib.sha256(b"stamped asset").hexdigest()}
        )
    monkeypatch.setattr(sync_pins, "read_build", {BUILD: invocation}.get)
    source = tmp_path / "pins.json"
    original = Sources(pins={name: Pin(url="old", sha256=HASH) for name in ("wheel", "extension")}).model_dump_json()
    source.write_text(original)
    sync_pins.main(["--source-commit", SOURCE])
    pins = Sources.model_validate_json(source.read_text()).pins
    assert pins["wheel"].url == (release_asset_url(published.tag_name, "wheel.whl") if complete else "old")
    assert pins["extension"].url == (release_asset_url(published.tag_name, "extension.zip") if complete else "old")


def test_dry_run_verifies_candidate_without_writing(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    published = SimpleNamespace(tag_name="release/bbr/sha256-" + "a" * 12, draft=False, prerelease=False)
    _configure(monkeypatch, tmp_path, {"bbr": "wheel.whl"}, {"bbr": published})
    source = tmp_path / "pins.json"
    original = Sources(pins={"bbr": Pin(url="old", sha256=HASH)}).model_dump_json()
    source.write_text(original)
    sync_pins.main(["--source-commit", SOURCE, "--dry-run"])
    assert source.read_text() == original
    assert not (tmp_path / "github-output").exists()


if __name__ == "__main__":
    pytest_bazel.main()
