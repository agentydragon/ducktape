module

public import EsmSplit.CoreJS.Fuel

@[expose] public section

namespace CoreJS.WindowGuard

def probe (key : String) := Expr.hasProp (.str key) (.prim (.globalRef "window") [])

def stmt (key message : String) :=
  Stmt.ite (probe key) (.throw (.str message)) (.block [])

variable {W : World}

/-- A lookup may change the state both when resolving window and when testing the key. -/
def Answers (W : World) (key : String) (start : W.σ) (reply : Bool) (finish : W.σ) : Prop :=
  ∃ middle, W.hostRef (.binding "window") start = some (.identity "window", middle) ∧
    W.hostIn "window" key middle = some (reply, finish)

theorem probe_ok (obj : W.hostInObject "window" = true)
    (key : String) (env : Env) (s : State W) (reply : Bool) (finish : W.σ)
    (answers : Answers W key s.world.state reply finish) :
    evalExpr 3 env (probe key) s =
      .ok (.bool reply) { s with world := { s.world with state := finish } } := by
  obtain ⟨middle, lookup, answer⟩ := answers
  have read : readObservedRef (.binding "window") s =
      .ok (.host "window") { s with world := { s.world with state := middle } } := by
    simp only [readObservedRef, M.bind_apply, readHostRef, worldAnswer, World.observeRef, lookup]
    cases h : W.errorRealm.isSome <;> rfl
  change (do
    let base ← readObservedRef (.binding "window")
    hasProp (.str key) base) s = _
  rw [M.bind_apply, read]
  change observeHostIn "window" key { s with world := { s.world with state := middle } } = _
  simp [observeHostIn, obj, worldAnswer, answer, pure]

private theorem step (obj : W.hostInObject "window" = true)
    (id : Nat) (key message : String) (env : Env) (s : State W) (reply : Bool) (finish : W.σ)
    (answers : Answers W key s.world.state reply finish) :
    runUnit 4 env id (stmt key message) s =
      if reply then .throw (.str message) { s with region := id + 1, world := { s.world with state := finish } }
      else .ok .normal { s with region := 0, world := { s.world with state := finish } } := by
  have step := probe_ok obj key env { s with region := id + 1 } reply finish answers
  simp only [runUnit, inRegion, modifyState, M.bind_apply, stmt, execStmt, step]
  cases reply <;> rfl

/-- Execute one linked guard at any sufficient bound. A true reply bypasses
the whole suffix, even when the world cannot answer its requests. On false
the suffix starts in the state left by the two host observations. -/
theorem run_guard (obj : W.hostInObject "window" = true)
    {fuel : Nat} (enough : 4 ≤ fuel) (id : Nat) (key message : String) (env : Env)
    (rest : List LinkedUnit) (s : State W) {reply : Bool} {finish : W.σ}
    (answers : Answers W key s.world.state reply finish) :
    runUnits fuel ((id, stmt key message, env) :: rest) s =
      if reply then .throw (.str message) { s with region := id + 1, world := { s.world with state := finish } }
      else runUnits fuel rest { s with region := 0, world := { s.world with state := finish } } := by
  have more : (runUnit 4 env id (stmt key message) : M W _) ⊑ runUnit fuel env id (stmt key message) := by
    unfold runUnit inRegion
    exact M.le_bind (M.le_refl _) fun _ =>
      M.le_bind ((mono 4 fuel enough).stmt env _) fun _ => M.le_refl _
  have first := step obj id key message env s reply finish answers
  have same := (more s).resolve_left (by rw [first]; cases reply <;> simp)
  rw [runUnits, M.bind_apply, ← same, first]
  cases reply <;> rfl

end CoreJS.WindowGuard

end
