"""Commit rendered trees to their branches and report a pull request's manifest diff.

Runs on the GitHub runner as `bb run //cluster/rendered:publish_bin`. Its input is the
`rendered-<sha>.tar` files `render.py` uploaded. A tar is data from the rendered commit's
own code: members are written straight into Git objects and never extracted to disk.

`--repo` is a partial clone: every commit, with trees and files fetched on demand. `git`
does that fetching and libgit2 cannot, so reads of existing objects go through `git`
and `pygit2` only writes new ones.
"""

import argparse
import os
import re
import subprocess
import tarfile
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path, PurePosixPath

import pygit2
from github import Auth, Github
from tenacity import Retrying, retry_if_exception_type, stop_after_attempt

from cluster.cdk8s.manifest_roots import FLUX_SOURCE_ROOTS
from cluster.rendered.pins import MARKER, apply_pins, read_pins
from cluster.rendered.trailer import SOURCE_TRAILER

PULL_REQUEST_BRANCH_PREFIX = "rendered-pr/"
COMMENT_MARKER = "<!-- rendered-manifests -->"
# GitHub rejects a comment over 65,536 characters; the summary and file table take the rest.
_INLINE_DIFF_LIMIT = 30_000
_FILE_ROW_LIMIT = 100
_COMMITTED_DIFFERENCE_LIMIT = 20


class HandEditedBranchError(Exception):
    """The branch tip is not a render, so publishing would discard someone's edit."""


class BranchMovedError(Exception):
    """The push was rejected, as when another writer moved the branch after its tip was read."""


class MissingPinsError(Exception):
    """The branch that holds the image pins does not exist, so the render would deploy seeds."""


class DivergedSourceError(Exception):
    """The source commit and the last rendered source are not on one line of history."""


class CommittedManifestsDifferError(Exception):
    """The render lacks or changes a file committed in its source commit."""


@dataclass(frozen=True)
class Published:
    commit: str


@dataclass(frozen=True)
class Skipped:
    reason: str


@dataclass(frozen=True)
class PullRequestRender:
    base_source: str
    base_commit: str
    head_source: str
    head_commit: str


@dataclass(frozen=True)
class CarriedPins:
    """Image pin values to set in a render, for the files under the image automation's update path."""

    root: str
    values: Mapping[str, str]

    def covers(self, path: str) -> bool:
        return path.startswith(f"{self.root}/")


@dataclass(frozen=True)
class FileChange:
    path: str
    # None for a binary file, which Git does not count lines for.
    added: int | None
    deleted: int | None


def _git(repo: Path, *args: str, stdin: bytes | None = None) -> str:
    return subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True, input=stdin).stdout.decode()


def _is_ancestor(repo: Path, ancestor: str, descendant: str) -> bool:
    result = subprocess.run(
        ["git", "-C", str(repo), "merge-base", "--is-ancestor", ancestor, descendant], capture_output=True, check=False
    )
    if result.returncode not in (0, 1):
        raise subprocess.CalledProcessError(result.returncode, result.args, result.stdout, result.stderr)
    return result.returncode == 0


def _member_path(member: tarfile.TarInfo) -> str:
    # libgit2 rejects `..` but stores an absolute path as given.
    path = PurePosixPath(member.name)
    if path.is_absolute() or ".." in path.parts:
        raise ValueError(f"unsafe path in rendered tar: {member.name=}")
    return path.as_posix()


def _source_executables(repo: Path, source: str) -> set[str]:
    """The executable files under the Flux source roots in the source commit."""
    listing = _git(repo, "ls-tree", "-r", "-z", source, "--", *FLUX_SOURCE_ROOTS)
    entries = (line.partition("\t") for line in listing.split("\0") if line)
    return {path for entry, _, path in entries if entry.startswith("100755 ")}


def commit_tar(repo: Path, *, tar_path: Path, source: str, parents: list[str], pins: CarriedPins | None) -> str:
    """Create the commit holding the tar's files with `pins` applied, and return its ID.

    The commit is a function of its arguments and the repository's configured identity,
    so a rerun produces the same ID. The files go into an in-memory index, where
    `git add` would apply the clone's sparse-checkout, ignore and attribute settings. The
    tar carries no modes (`assemble.py`): a file is executable when the source commit has
    it executable.
    """
    timestamp, subject = _git(repo, "log", "-1", "--format=%ct%n%s", source).splitlines()
    executables = _source_executables(repo, source)
    git_repo = pygit2.Repository(str(repo))
    index = pygit2.Index()
    pin_lines: list[str] = []
    with tarfile.open(tar_path) as tar:
        for member in tar:
            if not member.isfile():
                raise ValueError(f"unsupported member in rendered tar: {member.name=} {member.type=}")
            file = tar.extractfile(member)
            assert file is not None  # extractfile returns None only for non-files
            content = file.read()
            if MARKER.encode() in content:
                # Also with no pins to apply: a pull request's render then rejects a line
                # that would stop the branch publisher.
                carried = pins is not None and pins.covers(member.name)
                text = apply_pins(content.decode(), pins.values if pins is not None and carried else {})
                if carried:
                    pin_lines += [line for line in text.splitlines() if MARKER in line]
                content = text.encode()
            mode = pygit2.enums.FileMode.BLOB_EXECUTABLE if member.name in executables else pygit2.enums.FileMode.BLOB
            index.add(pygit2.IndexEntry(_member_path(member), git_repo.create_blob(content), mode))
    read_pins(pin_lines)  # Raises when one policy reference ends up with two values under the pins' root.
    identity = git_repo.default_signature
    signature = pygit2.Signature(identity.name, identity.email, int(timestamp), 0)
    return str(
        git_repo.create_commit(
            None,
            signature,
            signature,
            f"Render {source[:12]}: {subject}\n\n{SOURCE_TRAILER}: {source}\n",
            index.write_tree(git_repo),
            [pygit2.Oid(hex=parent) for parent in parents],
        )
    )


def _remote_branch_tip(repo: Path, remote: str, branch: str) -> str | None:
    listed = _git(repo, "ls-remote", remote, f"refs/heads/{branch}").split()
    if not listed:
        return None
    _git(repo, "fetch", "--quiet", "--no-tags", remote, listed[0])
    return listed[0]


def rendered_source(repo: Path, commit: str) -> str | None:
    """The source commit a rendered commit records, or None for a commit that is not a render."""
    return _git(repo, "log", "-1", f"--format=%(trailers:key={SOURCE_TRAILER},valueonly)", commit).strip() or None


def _pins(repo: Path, commit: str, root: str) -> CarriedPins:
    """The image pins under `root` in a rendered commit."""
    result = subprocess.run(
        ["git", "-C", str(repo), "grep", "-h", "-I", "--fixed-strings", MARKER, commit, "--", root],
        capture_output=True,
        text=True,
        check=False,
    )
    # 1: no line matches.
    if result.returncode not in (0, 1):
        raise subprocess.CalledProcessError(result.returncode, result.args, result.stdout, result.stderr)
    return CarriedPins(root=root, values=read_pins(result.stdout.splitlines()))


def _last_render(repo: Path, tip: str) -> tuple[str, str] | None:
    """The nearest render at or before `tip`, as (rendered commit, its source commit)."""
    log = _git(repo, "log", "--first-parent", f"--format=%H %(trailers:key={SOURCE_TRAILER},valueonly,separator=)", tip)
    for line in log.splitlines():
        commit, _, source = line.partition(" ")
        if source:
            return commit, source.strip()
    return None


def _only_pins_differ(repo: Path, base: str, head: str, root: str) -> bool:
    """Whether `head` is `base` with nothing but pin values under `root` changed."""
    pins = _pins(repo, head, root).values
    for line in _git(repo, "diff", "--name-status", "--no-renames", base, head).splitlines():
        status, _, path = line.partition("\t")
        if status != "M" or not path.startswith(f"{root}/"):
            return False
        if apply_pins(_git(repo, "show", f"{base}:{path}"), pins) != _git(repo, "show", f"{head}:{path}"):
            return False
    return True


def _previous_source(repo: Path, tip: str, *, carry_pins_under: str | None) -> str | None:
    """The source commit the tip stands for, or None when the tip holds a hand edit."""
    if carry_pins_under is None:
        return rendered_source(repo, tip)
    render = _last_render(repo, tip)
    if render is None:
        return None
    commit, source = render
    # The image automation commits pin values on top of a render; anything else is a hand edit.
    return source if commit == tip or _only_pins_differ(repo, commit, tip, carry_pins_under) else None


def _publish_branch_once(
    repo: Path,
    *,
    remote: str,
    branch: str,
    tar_path: Path,
    source: str,
    replace_hand_edit: bool,
    carry_pins_under: str | None,
) -> Published | Skipped:
    tip = _remote_branch_tip(repo, remote, branch)
    if tip is None and carry_pins_under is not None:
        raise MissingPinsError(
            f"{remote} has no {branch}, the only home of the image pins under {carry_pins_under}. "
            f"Push the last rendered commit back to {branch}, then rerun."
        )
    if tip is not None:
        previous = _previous_source(repo, tip, carry_pins_under=carry_pins_under)
        if previous is None:
            if not replace_hand_edit:
                raise HandEditedBranchError(
                    f"{branch} tip {tip} is not a render. Port the edit to the generator, "
                    "then rerun with --replace-hand-edit."
                )
        elif previous == source:
            return Skipped(f"{branch} already holds the render of {source}")
        elif _is_ancestor(repo, source, previous):
            return Skipped(f"{branch} holds the render of {previous}, which is newer than {source}")
        elif not _is_ancestor(repo, previous, source):
            raise DivergedSourceError(f"{source} does not descend from the last rendered source {previous}")
    commit = commit_tar(
        repo,
        tar_path=tar_path,
        source=source,
        parents=[] if tip is None else [tip],
        pins=_pins(repo, tip, carry_pins_under) if carry_pins_under is not None and tip is not None else None,
    )
    try:
        # Not forced, so a branch that moved since the tip was read rejects the push.
        _git(repo, "push", "--quiet", remote, f"{commit}:refs/heads/{branch}")
    except subprocess.CalledProcessError as error:
        raise BranchMovedError(f"push of {commit} to {branch} failed: {error.stderr.decode()}") from error
    return Published(commit)


def publish_branch(
    repo: Path,
    *,
    remote: str,
    branch: str,
    tar_path: Path,
    source: str,
    replace_hand_edit: bool,
    carry_pins_under: str | None,
    push_attempts: int,
) -> Published | Skipped:
    """Advance the rendered branch to the render of `source`, never backwards.

    With `carry_pins_under` the render takes the image pins under that directory, the
    image automation's update path, from the tip (`pins.py`). A tip that otherwise differs
    from a render is a break-glass edit: publishing stops until the fix is in the
    generator and someone reruns with `replace_hand_edit`.

    When the push loses to another writer, the publisher decides again from the new tip,
    `push_attempts` times in all.
    """
    for attempt in Retrying(
        stop=stop_after_attempt(push_attempts), retry=retry_if_exception_type(BranchMovedError), reraise=True
    ):
        with attempt:
            return _publish_branch_once(
                repo,
                remote=remote,
                branch=branch,
                tar_path=tar_path,
                source=source,
                replace_hand_edit=replace_hand_edit,
                carry_pins_under=carry_pins_under,
            )
    raise AssertionError("unreachable: Retrying returns or reraises")


def _fetch_missing_commit(repo: Path, remote: str, commit: str) -> None:
    """Fetch a commit the clone lacks: a fork's merge commit, when the clone is of the base branch."""
    present = subprocess.run(
        ["git", "-C", str(repo), "cat-file", "-e", f"{commit}^{{commit}}"],
        capture_output=True,
        check=False,
        # A partial clone would otherwise fetch the one object, without its parents.
        env={**os.environ, "GIT_NO_LAZY_FETCH": "1"},
    )
    if present.returncode != 0:
        _git(repo, "fetch", "--quiet", "--no-tags", remote, commit)


def publish_pull_request(repo: Path, *, remote: str, number: int, tar_dir: Path, head_source: str) -> PullRequestRender:
    """Push the base render and, on top of it, the head render to the pull request's branch.

    `head_source` is the pull request's merge commit; its first parent is the base.
    """
    _fetch_missing_commit(repo, remote, head_source)
    base_source = _git(repo, "rev-parse", "--verify", f"{head_source}^1").strip()
    base_commit = commit_tar(
        repo, tar_path=tar_dir / f"rendered-{base_source}.tar", source=base_source, parents=[], pins=None
    )
    head_commit = commit_tar(
        repo, tar_path=tar_dir / f"rendered-{head_source}.tar", source=head_source, parents=[base_commit], pins=None
    )
    _git(repo, "push", "--quiet", "--force", remote, f"{head_commit}:refs/heads/{PULL_REQUEST_BRANCH_PREFIX}{number}")
    return PullRequestRender(
        base_source=base_source, base_commit=base_commit, head_source=head_source, head_commit=head_commit
    )


def changed_files(repo: Path, base: str, head: str) -> list[FileChange]:
    changes = []
    for line in _git(repo, "diff", "--numstat", "--no-renames", base, head).splitlines():
        added, deleted, path = line.split("\t", 2)
        changes.append(
            FileChange(
                path=path, added=None if added == "-" else int(added), deleted=None if deleted == "-" else int(deleted)
            )
        )
    return changes


def changed_committed_files(repo: Path, *, source: str, rendered: str) -> list[str]:
    """Files committed under the Flux source roots in `source` that `rendered` lacks or holds
    with other content. Files only the render holds are the generator's output and are fine.
    `BUILD.bazel` files are left out of the render on purpose (`flux_source_files` in `defs.bzl`)."""
    status = _git(
        repo,
        "diff",
        "--name-status",
        "--no-renames",
        "--diff-filter=a",
        source,
        rendered,
        "--",
        *FLUX_SOURCE_ROOTS,
        ":(exclude,glob)**/BUILD.bazel",
    )
    return [line.partition("\t")[2] for line in status.splitlines()]


def render_comment(
    *,
    repository: str,
    render: PullRequestRender,
    changes: list[FileChange],
    diff: str,
    committed_differences: list[str],
) -> str:
    lines = [COMMENT_MARKER, "### Rendered manifest diff", ""]
    if changes:
        added = sum(change.added or 0 for change in changes)
        deleted = sum(change.deleted or 0 for change in changes)
        compare = f"https://github.com/{repository}/compare/{render.base_commit}...{render.head_commit}"
        lines += [
            f"**{len(changes)} files changed** (+{added} -{deleted}). [Full diff]({compare}).",
            "",
            "<details><summary>Changed files</summary>",
            "",
            "| File | Added | Removed |",
            "| --- | --: | --: |",
        ]
        for change in changes[:_FILE_ROW_LIMIT]:
            counts = "binary | " if change.added is None else f"{change.added} | {change.deleted}"
            lines.append(f"| `{change.path}` | {counts} |")
        if len(changes) > _FILE_ROW_LIMIT:
            lines.append(f"| {len(changes) - _FILE_ROW_LIMIT} more files | | |")
        lines += ["", "</details>", ""]
        if len(diff) <= _INLINE_DIFF_LIMIT:
            # Longer than any backtick run in the diff, so the diff cannot close the block.
            fence = "`" * max(5, 1 + max(map(len, re.findall("`+", diff)), default=0))
            lines += [
                "<details><summary>Diff</summary>",
                "",
                f"{fence}diff",
                diff.rstrip("\n"),
                fence,
                "",
                "</details>",
            ]
        else:
            lines.append(f"The diff is {len(diff):,} characters, too long to show here. Use the full diff link.")
    else:
        lines.append("This change does not alter the rendered manifests.")
    lines += ["", f"Rendered `{render.head_source[:12]}` against base `{render.base_source[:12]}`."]
    if committed_differences:
        shown = ", ".join(f"`{path}`" for path in committed_differences[:_COMMITTED_DIFFERENCE_LIMIT])
        more = len(committed_differences) - _COMMITTED_DIFFERENCE_LIMIT
        lines.append(
            f"**This render lacks or changes {len(committed_differences)} committed files**: {shown}"
            + (f" and {more} more" if more > 0 else "")
            + ". Regenerate a stale generated file; list a missing hand-written file in its package's "
            "`flux_source_files`."
        )
    return "\n".join(lines) + "\n"


def upsert_comment(*, github: Github, repository: str, number: int, body: str, create: bool) -> None:
    """Update the pull request's singleton comment; create it only when `create` is set."""
    issue = github.get_repo(repository).get_issue(number)
    existing = next(
        (comment for comment in issue.get_comments() if comment.user.type == "Bot" and COMMENT_MARKER in comment.body),
        None,
    )
    if existing is not None:
        existing.edit(body)
    elif create:
        issue.create_comment(body)


def _publish_branch_command(args: argparse.Namespace) -> None:
    tar_path = args.tar_dir / f"rendered-{args.source}.tar"
    outcome = publish_branch(
        args.repo,
        remote=args.remote,
        branch=args.branch,
        tar_path=tar_path,
        source=args.source,
        replace_hand_edit=args.replace_hand_edit,
        carry_pins_under=args.carry_pins_under,
        push_attempts=args.push_attempts,
    )
    if isinstance(outcome, Skipped):
        print(f"Skipped: {outcome.reason}")
        return
    print(f"Published {outcome.commit} to {args.branch}")
    if args.verify_committed:
        # The source commit's own pins, since the published commit may carry the branch's.
        unpinned = commit_tar(args.repo, tar_path=tar_path, source=args.source, parents=[], pins=None)
        if paths := changed_committed_files(args.repo, source=args.source, rendered=unpinned):
            raise CommittedManifestsDifferError(f"render of {args.source} lacks or changes committed {paths=}")


def _publish_pull_request_command(args: argparse.Namespace) -> None:
    render = publish_pull_request(
        args.repo, remote=args.remote, number=args.number, tar_dir=args.tar_dir, head_source=args.head_source
    )
    changes = changed_files(args.repo, render.base_commit, render.head_commit)
    paths = (
        changed_committed_files(args.repo, source=args.head_source, rendered=render.head_commit)
        if args.verify_committed
        else []
    )
    with Github(auth=Auth.Token(os.environ["GH_TOKEN"])) as github:
        upsert_comment(
            github=github,
            repository=args.repository,
            number=args.number,
            body=render_comment(
                repository=args.repository,
                render=render,
                changes=changes,
                diff=_git(args.repo, "diff", "--no-renames", render.base_commit, render.head_commit),
                committed_differences=paths,
            ),
            # A pull request that never changed the manifests gets no comment.
            create=bool(changes or paths),
        )
    print(f"Published {render.head_commit} over base {render.base_commit}; {len(changes)} files changed")
    if paths:
        raise CommittedManifestsDifferError(f"render of {args.head_source} lacks or changes committed {paths=}")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--repo",
        type=Path,
        required=True,
        help="Clone holding the source commits' history; its user.name and user.email author the rendered commits",
    )
    parser.add_argument("--remote", default="origin")
    parser.add_argument("--tar-dir", type=Path, required=True, help="Directory of rendered-<sha>.tar files")
    parser.add_argument(
        "--verify-committed",
        action="store_true",
        help="Fail when the render lacks or changes a file committed under the Flux source roots",
    )
    commands = parser.add_subparsers(required=True)

    branch = commands.add_parser("branch", help="Advance the rendered branch to a source commit's render")
    branch.add_argument("--branch", required=True)
    branch.add_argument("--source", required=True, help="Source commit ID")
    branch.add_argument("--replace-hand-edit", action="store_true", help="Publish over a tip that is not a render")
    branch.add_argument(
        "--carry-pins-under",
        metavar="DIRECTORY",
        help="Take the image pins under the image automation's update path from the branch tip, not the source commit",
    )
    branch.add_argument(
        "--push-attempts",
        type=int,
        # A push loses to the image automation only when both land within seconds of each other.
        default=3,
        help="Times to render and push before giving up, when another writer moves the branch (default: 3)",
    )
    branch.set_defaults(run=_publish_branch_command)

    pull_request = commands.add_parser("pull-request", help="Publish a pull request's base and head renders")
    pull_request.add_argument("--repository", required=True, help="OWNER/NAME")
    pull_request.add_argument("--number", type=int, required=True)
    pull_request.add_argument("--head-source", required=True, help="The pull request's merge commit ID")
    pull_request.set_defaults(run=_publish_pull_request_command)

    args = parser.parse_args()
    args.run(args)


if __name__ == "__main__":
    main()
