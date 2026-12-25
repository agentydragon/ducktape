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
    elif args == ["diff", "--name-status", "--no-renames", "-z", "base", "merge", "--"]:
        if previous := os.environ.get("REMOVED_FILE"):
            sys.stdout.write(f"D\0{previous}\0")
        sys.stdout.write(f"{os.environ.get('CHANGE_STATUS', 'M')}\0{os.environ['CHANGED_FILE']}\0")
    elif args and (args[0] == "fetch" or "checkout" in args):
        if "checkout" in args and "--force" not in args:
            raise SystemExit(f"checkout must discard generated changes: {args}")
    else:
        raise SystemExit(f"unexpected git args: {args}")


if __name__ == "__main__":
    main()
