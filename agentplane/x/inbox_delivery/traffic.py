"""Generate relative arrival times from coarse busy-mailbox histograms."""

from dataclasses import dataclass
from random import Random


@dataclass(frozen=True)
class Traffic:
    sizes: tuple[int, ...]
    small_episode_gaps: tuple[int, ...]
    large_episode_gaps: tuple[int, ...]


# Episode sizes 1, 2, 3, 5, 11, 20, 45. Within an episode, choose a gap
# histogram by episode size (<8 vs >=8 entries). Weights are relative.
PROFILES = {
    "bursty": Traffic((410, 160, 105, 175, 123, 25, 2), (24, 15, 7, 8, 22, 24), (35, 16, 8, 9, 18, 14)),
    "steady": Traffic((530, 180, 90, 130, 65, 5, 0), (13, 10, 7, 9, 28, 33), (30, 12, 8, 12, 19, 19)),
}


PAUSES = (range(10000, 20000), range(20000, 30000), range(30000, 60000), range(60000, 60001))
GAPS = (range(100), range(100, 500), range(500, 1000), range(1000, 2000), range(2000, 5000), range(5000, 10000))


def generate(profile: Traffic, entries: int, seed: int) -> list[int]:
    """Start at zero and truncate the final episode at the requested entry count."""
    if entries < 1:
        raise ValueError("Expected at least one entry")
    rng = Random(seed)
    arrivals: list[int] = []
    now = 0
    while len(arrivals) < entries:
        if arrivals:
            # The reference export caps quiet gaps at one minute.
            pause = rng.choices(PAUSES, [34, 17, 25, 24])[0]
            now += rng.choice(pause)
        size = rng.choices([1, 2, 3, 5, 11, 20, 45], profile.sizes)[0]
        weights = profile.small_episode_gaps if size < 8 else profile.large_episode_gaps
        arrivals.append(now)
        for _ in range(min(size - 1, entries - len(arrivals))):
            gap = rng.choices(GAPS, weights)[0]
            now += rng.choice(gap)
            arrivals.append(now)
    return arrivals
