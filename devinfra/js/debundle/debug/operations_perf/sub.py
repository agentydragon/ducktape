import collections
import re
import sys
from pathlib import Path

txt = Path(sys.argv[1]).read_text()
key = sys.argv[2]
depth = int(sys.argv[3]) if len(sys.argv) > 3 else 12
c: collections.Counter[str] = collections.Counter()
for s in txt.split("=== ")[1:]:
    if key not in s:
        continue
    inner = s.split("--- outer")[0]
    # main thread = the one with lean frames
    for th in inner.split("\nThread ")[1:]:
        fr = re.findall(r"in ([\w.]+) ", th)
        if sum(f.startswith("l_") for f in fr) > 1:
            fr = [re.sub(r"^l_|___redArg|___boxed|_spec__\d+", "", f) for f in fr if f.startswith("l_")]
            # dedupe consecutive
            d: list[str] = []
            for f in fr:
                if not d or d[-1] != f:
                    d.append(f)
            c[" < ".join(x[-60:] for x in d[:depth])] += 1
            break
for k, v in c.most_common(40):
    print(v, k)
    print()
