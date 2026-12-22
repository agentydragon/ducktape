import json
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.buildbuddy.ci.bes import BuildBuddyError, Invocation, Output, merge
from devinfra.ci.image_registry import Registry, repo_for
from devinfra.ci.plan_image_pushes import Image, decide, digest_uri, load_images, local_digests, main, matrix_include
from devinfra.ci.publication_test_verdicts import TestEvidence
from devinfra.ci.testing.fake_crane import FakeCrane
from devinfra.oci.crane import CraneError

NO_CI = TestEvidence(problem="no CI invocation")

BIN = "bazel-out/k8-fastbuild/bin"


def image(name: str = "airlock", target: str = "//airlock:image", test: str | None = None) -> Image:
    return Image(name=name, target=target, test=test, registry=Registry.GHCR)


def digest_output(label: str, path: str, uri: str = "bytestream://h/blobs/x/72") -> Output:
    return Output(label=label, path=path, uri=uri, digest="ignored", output_group="default")


def invocation(*outputs: Output) -> Invocation:
    return Invocation(outputs=list(outputs))


def test_outputs_are_found_by_label_not_by_guessing_a_path() -> None:
    """Most images are literally named `image`, and an external repo's directory is
    mangled by bzlmod — a path guess resolves to another image's file, silently."""
    inv = invocation(
        digest_output("//airlock:image.digest", f"{BIN}/airlock/image.json.sha256", "bytestream://h/blobs/air/72"),
        digest_output(
            "//props/backend:image.digest", f"{BIN}/props/backend/image.json.sha256", "bytestream://h/b/p/72"
        ),
    )
    by_label = inv.by_label()
    assert digest_uri(image(), by_label) == "bytestream://h/blobs/air/72"
    assert digest_uri(image(name="props-backend", target="//props/backend:image"), by_label) == "bytestream://h/b/p/72"


def test_an_image_the_build_never_produced_has_no_uri() -> None:
    """`//...` does not reach an external repository, so its digest is absent from
    every sweep and must take the slow path."""
    assert digest_uri(image(target="@repo//:image"), invocation().by_label()) is None


def test_the_same_digest_file_reported_twice_is_one_file() -> None:
    """bazel-ci reports two invocations and both name every non-test target."""
    same = digest_output("//airlock:image.digest", f"{BIN}/airlock/image.json.sha256")
    inv = merge([invocation(same), invocation(same)])
    assert inv is not None
    assert digest_uri(image(), inv.by_label()) == same.uri


def test_two_different_digest_files_for_one_label_pushes_that_image() -> None:
    """Which file is the digest is unknowable, so this image cannot be skipped.

    It must not decide anything about the others: the planner keeps going.
    """
    inv = invocation(
        digest_output("//airlock:image.digest", f"{BIN}/airlock/image.json.sha256"),
        digest_output("//airlock:image.digest", f"{BIN}/other/image.json.sha256"),
    )
    assert digest_uri(image(), inv.by_label()) is None


def test_the_digest_is_the_file_contents_not_the_file_digest() -> None:
    """A release's identity is its output's digest; an image's identity is inside
    the file, so the bytes have to be fetched."""
    inv = invocation(digest_output("//airlock:image.digest", f"{BIN}/airlock/image.json.sha256"))
    got = local_digests([image()], inv, lambda _: b"sha256:deadbeef\n")
    assert got == {"airlock": "sha256:deadbeef"}


def test_an_unreadable_blob_keeps_the_image(capsys: pytest.CaptureFixture[str]) -> None:
    def explode(_: str) -> bytes:
        raise BuildBuddyError("CAS unreachable")

    inv = invocation(digest_output("//airlock:image.digest", f"{BIN}/airlock/image.json.sha256"))
    assert local_digests([image()], inv, explode) == {}
    assert "could not read its digest" in capsys.readouterr().err


def test_missing_build_evidence_defers_to_push_jobs_without_contacting_the_registry(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    spec = tmp_path / "images.json"
    spec.write_text(
        json.dumps(
            {
                "images": {
                    "a": {"target": "//a:image", "registries": ["ghcr"]},
                    "b": {"target": "//b:image", "registries": ["gitlab"]},
                }
            }
        )
    )
    output = tmp_path / "output"
    monkeypatch.setenv("GITHUB_OUTPUT", str(output))

    main(["--spec", str(spec), "--crane", str(tmp_path / "nonexistent")])

    matrix, count = output.read_text().splitlines()
    assert count == "count=2"
    assert [row["image_name"] for row in json.loads(matrix.removeprefix("matrix="))["include"]] == ["a", "b"]


def test_unchanged_digest_is_not_pushed() -> None:
    subject = image(test="//airlock/...")
    crane = FakeCrane({subject.repo: {"latest": "sha256:same"}})
    decision = decide(subject, {"airlock": "sha256:same"}, crane)
    assert not decision.needs_push
    assert matrix_include([decision], NO_CI) == []
    assert not crane.pushed
    assert not crane.tagged


def test_changed_digest_is_pushed() -> None:
    subject = image(test="//airlock/...")
    crane = FakeCrane({subject.repo: {"latest": "sha256:old"}})
    decision = decide(subject, {"airlock": "sha256:new"}, crane)
    assert decision.needs_push
    assert matrix_include([decision], NO_CI)
    assert not crane.pushed
    assert not crane.tagged


def test_an_image_whose_gate_push_ci_already_failed_gets_no_job() -> None:
    decision = decide(image(test="//airlock:test"), {"airlock": "sha256:new"}, FakeCrane({}))
    assert decision.needs_push
    assert matrix_include([decision], TestEvidence(problem=None, failed_labels=frozenset({"//airlock:test"}))) == []


def test_main_emits_mixed_registry_destinations_to_github_output(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    spec = tmp_path / "images.json"
    spec.write_text(
        json.dumps(
            {
                "images": {
                    "ghcr-only": {"target": "//ghcr:image", "test": "//ghcr:test", "registries": ["ghcr"]},
                    "gitlab-only": {"target": "//gitlab:image", "registries": ["gitlab"]},
                    "both": {"target": "//both:image", "registries": ["ghcr", "gitlab"]},
                }
            }
        )
    )
    output = tmp_path / "output"
    monkeypatch.setenv("GITHUB_OUTPUT", str(output))
    crane = FakeCrane(
        {
            repo_for("ghcr-only", Registry.GHCR): {"latest": "sha256:old"},
            repo_for("gitlab-only", Registry.GITLAB): {"latest": "sha256:old"},
            repo_for("both", Registry.GHCR): {"latest": "sha256:new"},
        }
    )
    monkeypatch.setattr("devinfra.ci.plan_image_pushes.Crane", lambda _: crane)
    monkeypatch.setattr(
        "devinfra.ci.plan_image_pushes.local_digests",
        lambda images, *_: {subject.name: "sha256:new" for subject in images},
    )

    main(["--spec", str(spec)])

    matrix, count = output.read_text().splitlines()
    assert count == "count=3"
    assert json.loads(matrix.removeprefix("matrix="))["include"] == [
        {"image_name": "ghcr-only", "image": "//ghcr:image", "test_target": "//ghcr:test", "registry": "ghcr"},
        {"image_name": "gitlab-only", "image": "//gitlab:image", "test_target": "", "registry": "gitlab"},
        {"image_name": "both", "image": "//both:image", "test_target": "", "registry": "gitlab"},
    ]


def test_never_published_image_is_pushed() -> None:
    decision = decide(image(), {"airlock": "sha256:new"}, FakeCrane({}))
    assert decision.needs_push
    assert decision.published_digest is None
    assert matrix_include([decision], NO_CI)[0]["test_target"] == ""


def test_content_matching_an_older_publish_is_still_pushed() -> None:
    """Only the most recent publish counts. An image whose content reverts to what
    some earlier tag holds is a change from what is deployed, so it must go out."""
    subject = image()
    crane = FakeCrane({subject.repo: {"latest": "sha256:current", "devel-20260101000000-aaaaaaa": "sha256:reverted"}})
    assert decide(subject, {"airlock": "sha256:reverted"}, crane).needs_push


def test_registry_access_failure_stops_the_planner_before_it_writes_any_jobs(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    spec = tmp_path / "images.json"
    spec.write_text(
        json.dumps(
            {
                "images": {
                    "pending": {"target": "//p:image", "registries": ["ghcr"]},
                    "known": {"target": "//k:image", "registries": ["ghcr"]},
                }
            }
        )
    )
    output = tmp_path / "output"
    monkeypatch.setenv("GITHUB_OUTPUT", str(output))
    monkeypatch.setattr("devinfra.ci.plan_image_pushes.local_digests", lambda *_: {"known": "sha256:current"})
    crane = tmp_path / "crane"
    crane.write_text("#!/bin/sh\necho 'DENIED: requested access is denied' >&2\nexit 1\n")
    crane.chmod(0o755)

    with pytest.raises(CraneError, match="DENIED") as error:
        main(["--spec", str(spec), "--crane", str(crane)])

    assert error.value.command == ("digest", "ghcr.io/agentydragon/known:latest")
    assert not output.exists()


def test_load_images_rejects_a_field_it_does_not_understand(tmp_path: Path) -> None:
    """A misspelt key used to be ignored, which dropped an image's test gate or sent
    it to the wrong registry — silently, and only visible once it had published."""
    spec = tmp_path / "image_targets.json"
    spec.write_text(json.dumps({"images": {"a": {"target": "//a:image", "tests": "//a:test"}}}))
    with pytest.raises(ValueError, match="unknown field"):
        load_images(spec)


def test_load_images_requires_registries(tmp_path: Path) -> None:
    spec = tmp_path / "image_targets.json"
    spec.write_text(json.dumps({"images": {"a": {"target": "//a:image"}}}))
    with pytest.raises(ValueError, match="missing required field 'registries'"):
        load_images(spec)


@pytest.mark.parametrize("registries", [None, "gitlab", {"gitlab": True}, 1])
def test_load_images_rejects_invalid_registry_list_shapes(tmp_path: Path, registries: object) -> None:
    spec = tmp_path / "image_targets.json"
    spec.write_text(json.dumps({"images": {"a": {"target": "//a:image", "registries": registries}}}))
    with pytest.raises(ValueError, match="nonempty array"):
        load_images(spec)


@pytest.mark.parametrize("registries", [[], [1], ["gitlab", 2]])
def test_load_images_rejects_empty_or_non_string_registry_names(tmp_path: Path, registries: object) -> None:
    spec = tmp_path / "image_targets.json"
    spec.write_text(json.dumps({"images": {"a": {"target": "//a:image", "registries": registries}}}))
    with pytest.raises(ValueError, match=r"nonempty array|only strings"):
        load_images(spec)


def test_load_images_rejects_duplicate_registry_names(tmp_path: Path) -> None:
    spec = tmp_path / "image_targets.json"
    spec.write_text(json.dumps({"images": {"a": {"target": "//a:image", "registries": ["gitlab", "gitlab"]}}}))
    with pytest.raises(ValueError, match="duplicate registry name"):
        load_images(spec)


def test_load_images_rejects_an_unknown_registry(tmp_path: Path) -> None:
    spec = tmp_path / "image_targets.json"
    spec.write_text(json.dumps({"images": {"a": {"target": "//a:image", "registries": ["dockerhub"]}}}))
    with pytest.raises(ValueError, match="unknown registry name"):
        load_images(spec)


def test_every_checked_in_image_declares_a_usable_target() -> None:
    """An invariant over the roster rather than a copy of it: adding an image
    passes, a malformed label or unknown registry fails."""
    images = load_images(Path("devinfra/ci/image_targets.json"))
    assert images, "image_targets.json declares no images"
    for subject in images:
        assert "//" in subject.target, subject.name


if __name__ == "__main__":
    pytest_bazel.main()
