module

public import EsmSplit.CoreJS.Eval

@[expose] public section

namespace CoreJS.IndexedDefaultSnapshot

/-- At sufficient fuel, the executable default row reads a value once and
initializes its own cell with that value. It does not publish the read cell. -/
theorem snapshotStep {W : World} (n : Nat) (env : Env) (name : Name) :
    (execStmt (n + 2) env (.decl .const "default" (.var name)) : M W Flow) =
      (do
        let value ← readVar env name
        initVar env "default" value
        pure .normal) := by
  simp only [execStmt.eq_def, evalExpr.eq_def]

end CoreJS.IndexedDefaultSnapshot

end
