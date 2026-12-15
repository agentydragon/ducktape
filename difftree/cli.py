"""CLI entry point for difftree."""

import os
import stat
import subprocess
import sys

import click
from rich.console import Console

from difftree.config import Column, RenderConfig, SortMode, parse_columns
from difftree.diff_tree import DiffTree
from difftree.parser import parse_unified_diff
from difftree.tree import build_tree


def validate_columns(ctx, param, value):
    """Click callback to validate and parse column configuration."""
    try:
        return parse_columns(value)
    except ValueError as e:
        raise click.BadParameter(str(e))


def _read_diff_from_stdin() -> str:
    stdin = sys.stdin
    if stdin is None:
        return ""
    try:
        mode = os.fstat(stdin.fileno()).st_mode
    except OSError:
        return ""
    # A pipe can be empty while its producer is still generating the diff. Wait for EOF.
    # Only read pipes and regular files, since terminals and devices may never reach EOF.
    return stdin.read() if stat.S_ISFIFO(mode) or stat.S_ISREG(mode) else ""


@click.command()
@click.argument("diff_args", nargs=-1)
@click.option("--cached", is_flag=True, help="Show staged changes when running git diff")
@click.option(
    "--sort", type=click.Choice(SortMode, case_sensitive=False), default="size", show_default=True, help="Sort mode"
)
@click.option(
    "--columns",
    type=str,
    default="tree,counts,bars,percentages",
    callback=validate_columns,
    help="Columns to display (comma-separated): tree,counts,bars,percentages",
)
@click.option("--bar-width", type=int, default=20, help="Width of each progress bar (default: 20)")
@click.option("--max-depth", type=int, default=None, help="Maximum tree depth to display")
def main(
    diff_args: tuple[str, ...],
    cached: bool,
    sort: SortMode,
    columns: list[Column],
    bar_width: int,
    max_depth: int | None,
) -> None:
    """
    Visualize diffs as a tree with progress bars.

    Can read from stdin (piped input) or run git diff directly.

    Examples:

    \b
    # Show unstaged changes
    difftree

    \b
    # Show changes between commits
    difftree HEAD~1 HEAD

    \b
    # Show staged changes
    difftree --cached

    \b
    # Use as a pager (read from stdin)
    git diff | difftree
    svn diff | difftree

    \b
    # Sort alphabetically and show only tree and counts
    difftree --sort alpha --columns tree,counts

    \b
    # Minimal output (tree structure only)
    difftree --columns tree
    """
    try:
        diff = _read_diff_from_stdin()
        if not diff:
            command = ["git", "diff"]
            if cached:
                command.append("--cached")
            command.extend(diff_args)
            diff = subprocess.run(command, capture_output=True, text=True, check=True).stdout

        # Both a pager and `color.diff=always` can supply an ANSI-colored patch.
        changes = parse_unified_diff(click.unstyle(diff))

        if not changes:
            console = Console(stderr=True)
            console.print("No changes found.", style="yellow")
            sys.exit(0)

        root = build_tree(changes, sort_by=sort)
        config = RenderConfig(columns=columns, bar_width=bar_width, max_depth=max_depth)
        diff_tree = DiffTree(root, config=config)
        console = Console()
        console.print(diff_tree)

    except Exception as e:
        console = Console(stderr=True)
        console.print(f"Error: {e}", style="bold red")
        sys.exit(1)


if __name__ == "__main__":
    main()
