module

public import CoreJS.Modules.ProgramLink

public section

namespace AliasResolution

open CoreJS

-- A.first → B.second → A.third → B.last. A repeated module alone is
-- insufficient to diagnose a cycle. Only the last export differs below.
def chain (last : Name) : Program :=
  ⟨"A", [
    ⟨"A", [⟨"B", [{ imported := "second", localName := "s" }, { imported := "last", localName := "l" }]⟩], [],
      [{ publicName := "first", localName := "s" }, { publicName := "third", localName := "l" }]⟩,
    ⟨"B", [⟨"A", [{ imported := "third", localName := "t" }, { imported := "first", localName := "loop" }]⟩],
      [(0, .varDecl "cell")], [{ publicName := "second", localName := "t" }, { publicName := "last", localName := last }]⟩]⟩

theorem reaches_cell (a : Addr) :
    (chain "cell").importCell [(0, [("cell", a)])] "A" "first" = .ok a := by
  rfl

theorem rejects_cycle (a : Addr) :
    ∃ why, (chain "loop").importCell [(0, [("cell", a)])] "A" "first" = .error (.error .syntax why) := by
  exact ⟨_, rfl⟩

end AliasResolution

end
