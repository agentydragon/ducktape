import collections
import re
import sys
from pathlib import Path

txt = Path(sys.argv[1]).read_text()
rules = [  # (phase, substring) checked innermost-first priority order list below is outer-to-inner specificity
    ("ioWait:node", "IO_Process_output"),
    ("output:readJson(checked-output)", "ModuleFiles_compareDirectory"),
    ("output:decodeConstructedOutput", "decodeConstructedOutput"),
    ("output:programEq", "SyntaxMatch_programEq"),
    ("output:write manifests", "writeProgramManifest"),
    ("output:corePrograms", "corePrograms"),
    ("check:checkIdentities(Nodup)", "nodupDecidable"),
    ("check:sameUnits", "sameUnits"),
    ("check:checkLinkedMove", "checkLinkedMove"),
    ("check:checkProbePair", "checkProbePair"),
    ("check:EntryExports", "EntryExports"),
    ("check:move(plan)", "GraphPart_move"),
    ("decode:decodeOperationsModule", "decodeOperationsModule"),
    ("check:checkGraph", "checkGraph"),
    ("check:other", "GraphState"),
    ("discover:readJson+fromAST", "discover"),
    ("entry:readJson", "loadProgram"),
    ("entry:fromAST", "GraphModule_fromAST"),
    ("publish:other", "certifyOutput"),
]
c: collections.Counter[str] = collections.Counter()
n = 0
for s in txt.split("=== ")[1:]:
    th = [s] if "Debundle_Cli_main" in s else []
    n += 1
    if not th:
        c["(no main thread frames)"] += 1
        continue
    t = th[0]
    for name, sub in rules:
        if sub in t:
            c[name] += 1
            break
    else:
        c["other:" + (re.findall(r"in (l_\w+)", t) or ["?"])[-1][:80]] += 1
for k, v in sorted(c.items(), key=lambda x: -x[1]):
    print(f"{v:4d} {100 * v / n:5.1f}% {k}")
print("total", n)
