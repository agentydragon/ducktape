from __future__ import annotations

import json
from html.parser import HTMLParser
from typing import TYPE_CHECKING, ClassVar, Literal, cast

import pytest
import pytest_bazel

from devinfra.pr_visuals.bundle import target_slug
from devinfra.pr_visuals.comment_publishing import CommentUpdate, publish_pull_request_comment
from devinfra.pr_visuals.github_comment import (
    COMMENT_BUDGET,
    CommentKind,
    CommentState,
    error_comment_body,
    no_visual_comment_body,
    success_comment_body,
)
from devinfra.pr_visuals.metadata import ReviewAsset, ReviewIssue, ReviewTest

if TYPE_CHECKING:
    from github import Github
from devinfra.pr_visuals.testing.publisher import COMMENT_BASE_SHA, HEAD_SHA, comment_asset, review_test

OTHER_SHA = "fedcba9876543210fedcba9876543210fedcba98"
REPOSITORY = "agentydragon/ducktape"
COMMENT_URL = "https://v/commits/sha/"


def test_comment_bodies_link_commit_targets_and_report_errors() -> None:
    sha = "0123456789abcdef0123456789abcdef01234567"
    review_tests = [
        review_test(
            ReviewAsset(path="screen.png", label="Screen", case_id="ui/test_visual.py::test_screen"),
            target_label="//example:visuals",
            slug=target_slug("//example:visuals", repository="agentydragon/ducktape"),
            title="Example UI",
            merge_base_sha=None,
        )
    ]

    success = success_comment_body(
        repository="agentydragon/ducktape",
        commit_sha=sha,
        url="https://visuals/commits/sha/",
        review_tests=review_tests,
    )
    failure = error_comment_body(
        repository="agentydragon/ducktape",
        commit_sha=sha,
        error=ValueError("//example:visuals references missing artifact screen.png"),
    )

    assert "commit/0123456789abcdef0123456789abcdef01234567" in success
    assert "https://visuals/commits/sha/index.html" in success
    assert "tests/example-visuals-" in success
    assert "missing artifact screen.png" in failure

    warning = success_comment_body(
        repository="agentydragon/ducktape",
        commit_sha=sha,
        url="https://visuals/commits/sha/",
        review_tests=review_tests,
        ci_conclusion="failure",
        ci_failures=["//haku/console:x_test"],
    )
    assert "//haku/console:x_test" in warning

    no_visuals = no_visual_comment_body(
        repository="agentydragon/ducktape",
        commit_sha=sha,
        ci_conclusion="failure",
        ci_failures=["//haku/console:x_test"],
        details_url="https://github/actions/runs/1",
    )
    assert "https://github/actions/runs/1" in no_visuals


def _success_comment(commit_sha: str) -> str:
    return CommentUpdate(
        body=success_comment_body(
            repository=REPOSITORY, commit_sha=commit_sha, url="https://visuals/commits/sha/", review_tests=[]
        ),
        state=CommentState(commit_sha=commit_sha, kind="published", ci_conclusion="success"),
    ).render()


@pytest.mark.parametrize(
    ("existing_body", "kind", "ci_conclusion", "expected_edit", "expected_create"),
    [
        pytest.param(_success_comment(HEAD_SHA), "no_visual", "success", True, False, id="same-head-review"),
        pytest.param(_success_comment(OTHER_SHA), "no_visual", "success", True, False, id="older-review"),
        pytest.param(
            "<!-- pr-visuals {malformed} -->\nOld output", "no_visual", "success", True, False, id="malformed-metadata"
        ),
        pytest.param(
            f"<!-- pr-visuals -->\n## Visual review for [`{HEAD_SHA[:8]}`]"
            f"(https://github.com/{REPOSITORY}/commit/{HEAD_SHA})\n"
            "[Open visual review](https://visuals/commits/sha/index.html)",
            "no_visual",
            "success",
            True,
            False,
            id="legacy-markdown-review",
        ),
        pytest.param(None, "no_visual", "success", False, False, id="no-comment-for-empty-success"),
        pytest.param(None, "no_visual", "failure", False, True, id="failed-ci-empty-result"),
        pytest.param(_success_comment(HEAD_SHA), "published", "success", True, False, id="replace-review"),
        pytest.param(None, "published", "success", False, True, id="create-review"),
        pytest.param(None, "failure", "success", False, True, id="processing-error"),
    ],
)
def test_publish_pull_request_comment(
    existing_body: str | None, kind: CommentKind, ci_conclusion: str, expected_edit: bool, expected_create: bool
) -> None:
    edits: list[str] = []
    created: list[str] = []

    class FakeComment:
        body = existing_body
        user = type("User", (), {"type": "Bot"})()

        def edit(self, body: str) -> None:
            edits.append(body)

    class FakeIssue:
        def get_comments(self) -> list[FakeComment]:
            return [] if existing_body is None else [FakeComment()]

        def create_comment(self, body: str) -> None:
            created.append(body)

    class FakeGithub:
        def __init__(self, **_kwargs: object) -> None:
            pass

        def __enter__(self) -> FakeGithub:
            return self

        def __exit__(self, *_args: object) -> None:
            pass

        def get_repo(self, _repository: str) -> FakeGithub:
            return self

        def get_issue(self, _pull_request: int) -> FakeIssue:
            return FakeIssue()

    github = FakeGithub()
    update = CommentUpdate(
        body="replacement", state=CommentState(commit_sha=HEAD_SHA, kind=kind, ci_conclusion=ci_conclusion)
    )
    publish_pull_request_comment(github=cast("Github", github), repository=REPOSITORY, pull_request=4594, update=update)

    assert edits == ([update.render()] if expected_edit else [])
    assert created == ([update.render()] if expected_create else [])
    if expected_edit or expected_create:
        assert update.render().count("<!-- pr-visuals") == 1
        marker = update.render().split("\n", 1)[0]
        assert json.loads(marker.removeprefix("<!-- pr-visuals ").removesuffix(" -->")) == {
            "version": 1,
            "commit_sha": HEAD_SHA,
            "kind": kind,
            "ci_conclusion": ci_conclusion,
        }


def _comment_body(
    review_tests: list[ReviewTest],
    *,
    commit_sha: str = HEAD_SHA,
    base_sha: str = COMMENT_BASE_SHA,
    ci_details_url: str | None = None,
) -> str:
    return success_comment_body(
        repository="r",
        commit_sha=commit_sha,
        url=COMMENT_URL,
        review_tests=review_tests,
        base_sha=base_sha,
        ci_details_url=ci_details_url,
    )


class _CommentHtmlChecker(HTMLParser):
    void_elements: ClassVar[set[str]] = {
        "area",
        "base",
        "br",
        "col",
        "embed",
        "hr",
        "img",
        "input",
        "link",
        "meta",
        "param",
        "source",
        "track",
        "wbr",
    }

    def __init__(self) -> None:
        super().__init__()
        self.open_elements: list[str] = []

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag not in self.void_elements:
            self.open_elements.append(tag)

    def handle_endtag(self, tag: str) -> None:
        assert self.open_elements
        assert self.open_elements.pop() == tag


def test_success_comment_body_reports_counts_and_previews() -> None:
    body = _comment_body(
        [
            review_test(
                comment_asset(path="a.png", label="a", classification="modified", changed_fraction=0.5),
                comment_asset(path="b.png", label="b", classification="new"),
                comment_asset(path="c.png", label="c", classification="unchanged"),
            )
        ]
    )

    assert "<strong>1 modified</strong>, 1 new, 0 removed, 1 unchanged" in body
    assert "tests/ex-visuals-abcdef/baseline/a.png" in body
    assert "tests/ex-visuals-abcdef/a.png" in body
    assert "tests/ex-visuals-abcdef/diff/a.png" in body
    assert "tests/ex-visuals-abcdef/b.png" in body
    assert "50.0% changed" in body


def test_comment_template_escapes_html_and_keeps_links_well_formed() -> None:
    test = review_test(
        comment_asset(path="a|(x).png", label='<b title="x">a|b</b>', classification="modified", changed_fraction=0.5),
        target_label="//ex:has`tick <script>",
        slug="s",
        title='<script>alert("x")</script>',
        issues=[ReviewIssue(message="bad <script>")],
    )
    body = success_comment_body(
        repository="r",
        commit_sha="a" * 40,
        url="https://v/(branch)/",
        review_tests=[test],
        base_sha="b" * 40,
        ci_details_url="https://example.com/run?a=1&b=2",
    )
    parser = _CommentHtmlChecker()
    parser.feed(body)
    parser.close()

    assert "<script>" not in body
    assert "&lt;script&gt;" in body
    assert "&lt;b title=&#34;x&#34;&gt;" in body
    assert 'href="https://example.com/run?a=1&amp;b=2"' in body
    assert 'href="https://v/(branch)/tests/s/index.html"' in body
    assert "<th>Before</th>" in body
    assert not parser.open_elements


def test_comment_alerts_escape_html_inside_code() -> None:
    body = error_comment_body(
        repository="r",
        commit_sha="a" * 40,
        error=ValueError("bad <tag> ``` &"),
        ci_conclusion="failure",
        ci_failures=["//test:<unsafe>"],
    )

    assert "> [!WARNING]" in body
    assert "> [!CAUTION]" in body
    assert "> <li><code>//test:&lt;unsafe&gt;</code></li>" in body
    assert "<pre><code>bad &lt;tag&gt; ``` &amp;</code></pre>" in body


def test_comment_budget_skips_oversized_preview_and_keeps_later_target() -> None:
    review_tests = [
        review_test(
            comment_asset(
                path=f"{'x' * COMMENT_BUDGET}.png", label="oversized", classification="modified", changed_fraction=0.95
            ),
            target_label="//a:large",
            slug="large",
        ),
        review_test(
            comment_asset(path="small.png", label="small", classification="modified", changed_fraction=0.4),
            target_label="//b:small",
            slug="small",
        ),
    ]
    body = _comment_body(review_tests, commit_sha="a" * 40, base_sha="b" * 40)
    rendered = CommentUpdate(body=body, state=CommentState("a" * 40, "published", "startup_failure")).render()

    assert '<a href="https://v/commits/sha/tests/large/index.html"><code>//a:large</code></a>' in body
    assert '<a href="https://v/commits/sha/tests/small/index.html"><code>//b:small</code></a>' in body
    assert "tests/small/small.png" in body
    assert "1 screenshot comparison omitted for length" in body
    assert body.count("<table>") == 1
    assert len(rendered.encode("utf-16-le")) // 2 <= COMMENT_BUDGET


def test_comment_budget_prioritizes_previews_for_large_target() -> None:
    assets = [
        comment_asset(
            path=f"screen-{index:03d}.png",
            label=f"screen {index:03d}",
            classification="modified",
            changed_fraction=1 - index / 1000,
        )
        for index in range(100)
    ]
    body = _comment_body([review_test(*assets)])
    rendered = CommentUpdate(body=body, state=CommentState(HEAD_SHA, "published", "startup_failure")).render()
    parser = _CommentHtmlChecker()
    parser.feed(body)
    parser.close()
    shown = body.count("<table>")

    assert shown > 0
    assert "screen-000.png" in body
    assert "screen-001.png" in body
    assert body.index("screen-000.png") < body.index("screen-001.png")
    assert "screen-099.png" not in body
    assert f"{len(assets) - shown} screenshot comparison" in body
    assert '<a href="https://v/commits/sha/index.html">Full gallery</a>' in body
    assert len(rendered.encode("utf-16-le")) // 2 <= COMMENT_BUDGET
    assert not parser.open_elements


def test_comment_budget_bounds_pathological_labels_and_keeps_html_well_formed() -> None:
    target_label = "//" + "target" * 1_000
    asset_label = "state " + "label" * 1_000
    body = _comment_body(
        [
            review_test(
                comment_asset(path="state.png", label=asset_label, classification="modified", changed_fraction=0.6),
                target_label=target_label,
                slug="bounded-labels",
            )
        ]
    )
    rendered = CommentUpdate(body=body, state=CommentState(HEAD_SHA, "published", "startup_failure")).render()
    parser = _CommentHtmlChecker()
    parser.feed(body)
    parser.close()

    assert target_label not in body
    assert asset_label not in body
    assert "…" in body
    assert len(rendered.encode("utf-16-le")) // 2 <= COMMENT_BUDGET
    assert not parser.open_elements


def test_comment_budget_distributes_previews_across_targets() -> None:
    review_tests = [
        review_test(
            *[
                comment_asset(
                    path=f"{target_index}/{asset_index}.png",
                    label="screenshot",
                    classification="modified",
                    changed_fraction=0.8,
                )
                for asset_index in range(20)
            ],
            target_label=f"//target-{target_index:02d}:screenshots",
            slug=f"target-{target_index:02d}",
        )
        for target_index in range(12)
    ]
    body = _comment_body(review_tests, commit_sha="a" * 40, base_sha="b" * 40)
    positions = [
        body.index(f'<summary><a href="https://v/commits/sha/tests/target-{index:02d}/index.html">')
        for index in range(12)
    ]
    table_counts = [
        body[positions[index] : positions[index + 1] if index + 1 < len(positions) else len(body)].count("<table>")
        for index in range(len(positions))
    ]

    assert min(table_counts) >= 2
    assert max(table_counts) - min(table_counts) <= 1
    assert len(body.encode("utf-16-le")) // 2 <= COMMENT_BUDGET


def test_comment_shows_fallback_baseline_and_handles_dimension_change() -> None:
    body = _comment_body(
        [
            review_test(
                comment_asset(
                    path="a.png",
                    label="a",
                    classification="modified",
                    changed_fraction=0.4,
                    candidate_dimensions=[8, 10],
                    baseline_dimensions=[16, 16],
                    dimension_changed=True,
                    baseline_stale=True,
                ),
                base_sha="fedcba9876543210fedcba9876543210fedcba98",
                merge_base_sha="1111111122222222333333334444444455555555",
                baseline_fallback=True,
            )
        ]
    )

    assert "[!WARNING]" in body
    assert "<code>fedcba98</code>" in body
    assert "not merge base <code>11111111</code>" in body
    assert "stale baseline" in body
    assert "baseline/a.png" in body
    assert "diff/a.png" not in body


@pytest.mark.parametrize(("classification", "warned"), [("modified", True), ("unchanged", False)])
def test_comment_warns_about_baseline_configuration_only_for_changes(
    classification: Literal["modified", "unchanged"], warned: bool
) -> None:
    test = review_test(comment_asset(path="a.png", label="a", classification=classification)).model_copy(
        update={"configuration": "new", "baseline_configuration": "old"}
    )
    assert ("different Bazel settings" in _comment_body([test])) == warned


def test_new_assets_get_previews_without_modified_assets() -> None:
    body = _comment_body(
        [
            review_test(
                comment_asset(path="a.png", label="a", classification="new"),
                comment_asset(path="b.png", label="b", classification="new"),
                comment_asset(path="c.png", label="c", classification="unchanged"),
            )
        ]
    )

    assert "tests/ex-visuals-abcdef/a.png" in body
    assert "tests/ex-visuals-abcdef/b.png" in body
    assert body.count("<img ") == 2


if __name__ == "__main__":
    pytest_bazel.main()
