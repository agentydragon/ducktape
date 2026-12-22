module

public import EsmSplit.CoreJS.Modules.ProgramLink

public section

namespace AliasResolution

open CoreJS

-- A.first → B.second → A.third → B.last. A repeated module alone is
-- insufficient to diagnose a cycle. Only the last export differs below.
def chain (last : Name) : Program :=
  ⟨"A", [
    ⟨"A", [⟨"B", [("second", "s"), ("last", "l")]⟩], [],
      [("first", "s"), ("third", "l")]⟩,
    ⟨"B", [⟨"A", [("third", "t"), ("first", "loop")]⟩], [(0, .varDecl "cell")],
      [("second", "t"), ("last", last)]⟩]⟩

theorem reaches_cell (a : Addr) :
    (chain "cell").importCell [(0, [("cell", a)])] "A" "first" = .ok a := by
  rfl

theorem rejects_cycle (a : Addr) :
    ∃ why, (chain "loop").importCell [(0, [("cell", a)])] "A" "first" = .error (.error .syntax why) := by
  exact ⟨_, rfl⟩

end AliasResolution

end
