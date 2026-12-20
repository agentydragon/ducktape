module

public import EsmSplit.CoreJS.Modules.ProgramLink

public section

namespace CoreJS.BlockHoisting

/-- A module block contributes only its hoisted names to the linker's frame.
The block's lexical names will instead be allocated when execution reaches it. -/
theorem bindings (body : List Stmt) :
    (Stmt.block body).bindings =
      (varNamesOf body).eraseDups.map fun x => (x, ⟨some .undef, true⟩) := by
  simp [Stmt.bindings, varNamesOf, Stmt.varNames, lexDecls]

end CoreJS.BlockHoisting
