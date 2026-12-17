"""Compare SeaweedFS 4.55 volume.fsck scratch files locally without printing paths or cookies."""

import hashlib
import struct
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import BinaryIO

# Standard 4-byte offsets. The last record for a key wins, including tombstones.
INDEX = struct.Struct(">QIi")
HEADER = struct.Struct(">QII")
LENGTH = struct.Struct(">I")


def live_index(data: bytes) -> dict[int, int]:
    if len(data) % INDEX.size:
        raise ValueError("truncated index")
    live: dict[int, int] = {}
    for key, offset, size in INDEX.iter_unpack(data):
        if not offset or size < 0:
            live.pop(key, None)
        else:
            live[key] = size
    return live


def read_exact(stream: BinaryIO, length: int) -> bytes:
    if length > 1 << 20:
        raise ValueError("oversized field")
    data = stream.read(length)
    if len(data) != length:
        raise ValueError("truncated reference")
    return data


def references(stream: BinaryIO) -> Iterator[tuple[int, int, bytes]]:
    while header := stream.read(HEADER.size):
        if len(header) != HEADER.size:
            raise ValueError("truncated header")
        key, cookie, size = HEADER.unpack(header)
        path = read_exact(stream, size)
        if not path.startswith(b"/"):
            raise ValueError("invalid path")
        (link_size,) = LENGTH.unpack(read_exact(stream, LENGTH.size))
        read_exact(stream, link_size)
        yield key, cookie, path


@dataclass(frozen=True)
class Comparison:
    missing_both: set[int]
    referenced_once: set[int]
    orphan_left: set[int]
    orphan_right: set[int]
    orphan_both: set[int]
    size_conflicts: set[int]

    @property
    def one_sided(self) -> bool:
        return not (self.missing_both or self.referenced_once or self.orphan_both or self.size_conflicts) and bool(
            self.orphan_left
        ) != bool(self.orphan_right)


def compare(left: dict[int, int], right: dict[int, int], refs: set[int]) -> Comparison:
    shared = left.keys() & right.keys()
    unique = left.keys() ^ right.keys()
    return Comparison(
        missing_both=refs - left.keys() - right.keys(),
        referenced_once=refs & unique,
        orphan_left=left.keys() - right.keys() - refs,
        orphan_right=right.keys() - left.keys() - refs,
        orphan_both=shared - refs,
        size_conflicts={key for key in shared if left[key] != right[key]},
    )


def snapshot(directory: Path, volume: int) -> tuple[dict[str, dict[int, int]], set[int]]:
    indexes = {
        p.name.removesuffix(f"_{volume}.idx"): live_index(p.read_bytes())
        for p in sorted(directory.glob(f"*_{volume}.idx"))
    }
    if len(indexes) != 2 or not all(indexes.values()):
        raise ValueError("expected two nonempty replica indexes")
    with (directory / f"{volume}.fid").open("rb") as stream:
        refs = {key for key, _, _ in references(stream)}
    if not refs:
        raise ValueError("no filer references, investigate coverage")
    return indexes, refs


def fingerprint(keys: set[int]) -> str:
    return hashlib.sha256(b"".join(key.to_bytes(8, "big") for key in sorted(keys))).hexdigest()


def read_report(lines: Iterator[str]) -> dict[tuple[str, int], set[int]]:
    """Parse fsck -v dataNode headers and their immediately following orphan IDs."""
    result: dict[tuple[str, int], set[int]] = {}
    for header in lines:
        fields = header.split()
        if not fields or not fields[0].startswith("dataNode:"):
            raise ValueError("missing replica header")
        node = fields[0].removeprefix("dataNode:")
        volume = int(fields[1].removeprefix("volume:"))
        count = int(next(f for f in fields if f.startswith("orphan:")).removeprefix("orphan:"))
        if count <= 0 or (node, volume) in result:
            raise ValueError("invalid replica group")
        keys: set[int] = set()
        for _ in range(count):
            fid = next(lines, "").strip().split(":", 1)[-1]
            vid, sep, token = fid.partition(",")
            if not sep or vid != str(volume) or not token.endswith("00000000"):
                raise ValueError("unexpected orphan ID")
            keys.add(int(token[:-8], 16))
        if len(keys) != count:
            raise ValueError("duplicate orphan ID")
        result[node, volume] = keys
    return result


def verify_report(
    indexes: dict[str, dict[int, int]], refs: set[int], report: dict[tuple[str, int], set[int]], volume: int
) -> bool:
    """Reject even one extra key, including a recent orphan excluded by the age filter."""
    expected = {node: index.keys() - refs for node, index in indexes.items() if index.keys() - refs}
    return expected == {node: keys for (node, vid), keys in report.items() if vid == volume}
