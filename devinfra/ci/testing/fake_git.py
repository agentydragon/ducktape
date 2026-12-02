#!/bin/python
import os
import sys


def main() -> None:
    args = sys.argv[1:]
    if args[:2] == ["rev-parse", "HEAD"]:
        print("merge")
    elif args[:2] == ["rev-parse", "merge^1"]:
        print("base")
    elif args[:2] == ["rev-parse", "merge^2"]:
        print("pr-head")
    elif args[:2] == ["diff", "--name-only"]:
        print(os.environ["CHANGED_FILE"], end="\0")
    elif args[:3] == ["--literal-pathspecs", "grep", "-l"]:
        if args[7:10] != ["base", "merge", "--"] or args[10:] != [os.environ["CHANGED_FILE"]]:
            raise SystemExit(f"unexpected BUILD inspection: {args}")
        matches = [
            f"{revision}:{os.environ['CHANGED_FILE']}"
            for revision in ("base", "merge")
            if "package" in os.environ.get(f"BUILD_{revision.upper()}", "")
        ]
        if not matches:
            raise SystemExit(1)
        print(*matches, sep="\0", end="\0")
    elif args[0] == "show":
        revision, _, _ = args[1].partition(":")
        print(os.environ[f"BUILD_{revision.upper()}"])
    elif args and (args[0] == "fetch" or "checkout" in args):
        if "checkout" in args and "--force" not in args:
            raise SystemExit(f"checkout must discard generated changes: {args}")
    else:
        raise SystemExit(f"unexpected git args: {args}")


if __name__ == "__main__":
    main()
