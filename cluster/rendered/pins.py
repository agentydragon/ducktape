"""Image pins: the values on lines that carry a Flux `$imagepolicy` setter marker.

Flux's image automation writes these values on the rendered branch, so a new render takes
them from the branch tip, not from the source commit (README.md § Image pins). A pin is
keyed by its marker's policy reference: the automation sets every line of one reference
to the same value, wherever the line sits.
"""

import re
from collections.abc import Iterable, Mapping

MARKER = "$imagepolicy"
_PIN_LINE = re.compile(
    r'^(?P<field>\s*(?:- )?[\w.-]+:\s*)(?P<value>\S+)(?P<marker>\s*# \{"\$imagepolicy": "(?P<reference>[^"]+)"\}\s*)$'
)


class PinLineError(Exception):
    """A line mentions the setter marker in a form the automation's lines do not take."""


class ConflictingPinsError(Exception):
    """One policy reference carries two values in one tree."""


def _match(line: str) -> re.Match[str]:
    match = _PIN_LINE.match(line)
    if match is None:
        raise PinLineError(f"not a pin line: {line=}")
    return match


def read_pins(lines: Iterable[str]) -> dict[str, str]:
    """Policy reference -> value, from lines that each carry a marker."""
    pins: dict[str, str] = {}
    for line in lines:
        match = _match(line)
        value = pins.setdefault(match["reference"], match["value"])
        if value != match["value"]:
            raise ConflictingPinsError(f"{match['reference']} is pinned to both {value} and {match['value']}")
    return pins


def apply_pins(content: str, pins: Mapping[str, str]) -> str:
    """`content` with each pin line set to its reference's value; a reference `pins` lacks keeps its own."""

    def pinned(line: str) -> str:
        if MARKER not in line:
            return line
        match = _match(line.rstrip("\n"))
        value = pins.get(match["reference"], match["value"])
        return f"{match['field']}{value}{match['marker']}" + ("\n" if line.endswith("\n") else "")

    return "".join(pinned(line) for line in content.splitlines(keepends=True))


def without_value(line: str) -> str | None:
    """The pin line with its value removed, or None for any other line."""
    match = _PIN_LINE.match(line)
    return None if match is None else f"{match['field']}{match['marker']}"
