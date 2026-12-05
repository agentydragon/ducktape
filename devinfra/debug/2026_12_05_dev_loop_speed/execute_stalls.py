"""List remote spawns whose Execute call stalled, from a Bazel JSON profile.

Usage: python3 execute_stalls.py <invocation-id> <command.profile.gz>  (bbapi tool-log download <id> command.profile.gz)

Per "execute remotely" span, one TSV row per gap > 60 s:
  invocation, gap start (epoch s), gap end (epoch s), gap s, kind, action
kind = resent: an Execute request got no executor progress before Bazel sent another;
       late:   executor progress ended, then nothing until the next request or the span end.
Candidates only. Confirm each against `bbapi --json execution <id>`: a stall has no execution of
that target running in the gap (long tests show up as `late` too).
"""

import gzip
import json
import sys

THRESH_S = 60.0
PROGRESS = {"queue", "pre-fetch", "fetch", "execute"}

inv, path = sys.argv[1], sys.argv[2]
with gzip.open(path) as f:
    profile = json.load(f)
start_s = profile["otherData"]["profile_start_ts"] / 1e3
by_tid: dict[int, list[dict]] = {}
for e in profile["traceEvents"]:
    if "ts" in e and e.get("ph") in ("X", "i", "I"):
        by_tid.setdefault(e["tid"], []).append(e)


def row(a_us: float, b_us: float, kind: str, action: str) -> None:
    print(f"{inv}\t{start_s + a_us / 1e6:.3f}\t{start_s + b_us / 1e6:.3f}\t{(b_us - a_us) / 1e6:.1f}\t{kind}\t{action}")


for events in by_tid.values():
    events.sort(key=lambda e: e["ts"])
    actions = [e for e in events if e.get("cat") == "action processing"]
    for span in (e for e in events if e.get("name") == "execute remotely"):
        s, t = span["ts"], span["ts"] + span.get("dur", 0)
        inner = [e for e in events if s <= e["ts"] <= t and e is not span]
        action = next((a["name"] for a in reversed(actions) if a["ts"] <= s <= a["ts"] + a.get("dur", 0)), "?")
        sends = [e["ts"] for e in inner if e.get("name") == "send Execute request"]
        progress = [e["ts"] for e in inner if e.get("name") in PROGRESS]
        ends = [e["ts"] + e.get("dur", 0) for e in inner if e.get("name") in PROGRESS | {"upload"}]
        for i, sent in enumerate(sends):
            nxt = min([p for p in progress if p >= sent] + sends[i + 1 :] + [t])
            if (nxt - sent) / 1e6 > THRESH_S and nxt in sends[i + 1 :]:
                row(sent, nxt, "resent", action)
        for bound in [*sends[1:], t]:
            done = [p for p in ends if p <= bound]
            if done and (bound - max(done)) / 1e6 > THRESH_S and not [p for p in progress if max(done) < p <= bound]:
                row(max(done), bound, "late", action)
