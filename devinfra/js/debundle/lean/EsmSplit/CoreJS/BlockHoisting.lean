module

public import EsmSplit.CoreJS.Eval

public section

namespace CoreJS.BlockHoisting

/-- A module block contributes only its hoisted names to the linker's frame.
The block's lexical names will instead be allocated when execution reaches it. -/
theorem bindings (body : List Stmt) :
    (Stmt.block body).bindings =
      (varNamesOf body).eraseDups.map fun x => (x, ⟨some .undef, true⟩) := by
  simp [Stmt.bindings, varNamesOf, Stmt.varNames, lexDecls]

/-- Braces around a single var declaration do not change the environment used
for the initializer or its write. Account for entering the block and statement list. -/
theorem singleVar {W : World} (env : Env) (s : State W) (fuel : Nat) (x : Name) (init : Expr) :
    execStmt (fuel + 3) env (.block [.decl .var x init]) s =
      execStmt (fuel + 1) env (.decl .var x init) s := by
  change (continueBody (execStmt (fuel + 1) env (.decl .var x init)) (pure .normal)) s = _
  rw [continueBody, M.bind_apply]
  cases execStmt (fuel + 1) env (.decl .var x init) s with
  | ok flow _ => cases flow <;> rfl
  | _ => rfl

end CoreJS.BlockHoisting
