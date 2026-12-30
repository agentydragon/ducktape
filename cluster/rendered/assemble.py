"""Write the rendered tree's tar: the generator's output and the hand-written files beside it."""

import argparse
import tarfile
from pathlib import Path


def write_tar(files: dict[str, Path], tar_path: Path) -> None:
    """Write `files` (tar path to source file) as a tar that depends only on names and contents."""
    with tarfile.open(tar_path, "w") as tar:
        for name in sorted(files):
            info = tarfile.TarInfo(name)
            info.size = files[name].stat().st_size
            info.mode = 0o644
            with files[name].open("rb") as content:
                tar.addfile(info, content)


def tree_files(*, hand_written: dict[str, Path], synthesized: Path) -> dict[str, Path]:
    generated = {path.relative_to(synthesized).as_posix(): path for path in synthesized.rglob("*") if path.is_file()}
    if both := sorted(hand_written.keys() & generated.keys()):
        raise ValueError(f"files both generated and hand-written: {both}")
    return hand_written | generated


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--synthesized", type=Path, required=True)
    parser.add_argument("--hand-written", type=Path, required=True, help="File of `<tar path>=<source file>` lines.")
    args = parser.parse_args()
    hand_written = {
        name: Path(source)
        for name, _, source in (line.partition("=") for line in args.hand_written.read_text().splitlines())
    }
    write_tar(tree_files(hand_written=hand_written, synthesized=args.synthesized), args.output)


if __name__ == "__main__":
    main()
