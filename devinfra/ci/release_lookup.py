"""Check a GitHub release by exact tag without treating lookup errors as absence."""

import argparse
import subprocess
from urllib.parse import quote

REPO = "agentydragon/ducktape"


class ReleaseLookupError(RuntimeError):
    pass


def release_exists(tag: str, *, repository: str = REPO) -> bool:
    endpoint = f"repos/{repository}/releases/tags/{quote(tag, safe='')}"
    result = subprocess.run(
        ["gh", "api", "--include", "--silent", endpoint], capture_output=True, text=True, check=False, timeout=30
    )
    if result.returncode == 0:
        return True
    # --include prints a status line even when GitHub answers with an HTTP error.
    status_line = result.stdout.partition("\n")[0]
    fields = status_line.split()
    if len(fields) >= 2 and fields[0].startswith("HTTP/") and fields[1] == "404":
        return False
    detail = result.stderr.strip() or status_line or f"gh exited with status {result.returncode}"
    raise ReleaseLookupError(f"GitHub could not check release {tag}: {detail!r}")


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repository", default=REPO)
    parser.add_argument("tag")
    args = parser.parse_args(argv)
    try:
        exists = release_exists(args.tag, repository=args.repository)
    except (ReleaseLookupError, OSError, subprocess.SubprocessError) as error:
        parser.exit(1, f"::error::Release lookup failed: {error}\n")
    print("false" if exists else "true")  # `should_release` in the release action.


if __name__ == "__main__":
    main()
