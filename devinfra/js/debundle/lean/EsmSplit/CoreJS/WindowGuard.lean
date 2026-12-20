module

public import EsmSplit.CoreJS.Machine.Machine

@[expose] public section

namespace CoreJS.WindowGuard

open Machine

def probe (key : String) := Expr.hasProp (.str key) (.prim (.globalRef "window") [])

def stmt (key message : String) :=
  Stmt.ite (probe key) (.throw (.str message)) (.block [])

variable {W : World}

/-- A lookup may change the state both when resolving window and when testing the key. -/
def Answers (W : World) (key : String) (start : W.σ) (reply : Bool) (finish : W.σ) : Prop :=
  ∃ middle, W.hostRef (.binding "window") start = some (.identity "window", middle) ∧
    W.hostIn "window" key middle = some (reply, finish)

/-- [The in operator](https://tc39.es/ecma262/#sec-relational-operators-runtime-semantics-evaluation)
evaluates the key and then the base. Six transitions put the resolved
identity above the saved key. HasProperty still needs a separate reply. -/
private theorem resolveWindow (key : String) (env : Env) (k : List Frame) (s : State W)
    {middle : W.σ} (lookup : W.hostRef (.binding "window") s.world.state = some (.identity "window", middle))
    (n : Nat) :
    run (n + 6) (.expr env (probe key), k) s =
      run n (.ret (.val (.host "window")), .hasBase (.str key) :: k)
        { s with world := { s.world with state := middle } } := by
  have read : readObservedRef (.binding "window") s =
      .ok (.host "window") { s with world := { s.world with state := middle } } := by
    simp only [readObservedRef, M.bind_apply, readHostRef_direct s lookup]
    cases h : W.errorRealm.isSome <;> rfl
  change ((Next.over (.hasBase (.str key) :: k) <$> guarded (do
    give (.val (← readObservedRef (.binding "window"))))) >>= run n) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
  rfl

theorem probe_ok (obj : W.hostInObject "window" = true)
    (key : String) (env : Env) (s : State W) (reply : Bool) (finish : W.σ)
    (answers : Answers W key s.world.state reply finish) (k : List Frame) (n : Nat) :
    run (n + 7) (.expr env (probe key), k) s =
      run n (.ret (.val (.bool reply)), k) { s with world := { s.world with state := finish } } := by
  obtain ⟨middle, lookup, answer⟩ := answers
  let t := { s with world := { s.world with state := middle } }
  have hit : observeHostIn "window" key t =
      .ok (.bool reply) { s with world := { s.world with state := finish } } := by
    simp [t, observeHostIn, obj, worldAnswer, World.respond, answer, pure]
  rw [resolveWindow key env k s lookup (n+1)]
  change ((Next.over k <$> guarded (do give (.val (← observeHostIn "window" key)))) >>= run n) t = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, hit]
  rfl

/-- A missing HasProperty answer stops at the state reached by resolving
the binding. No continuation runs, even with spare fuel. -/
theorem probe_unanswered (obj : W.hostInObject "window" = true)
    (key : String) (env : Env) (s : State W) {middle : W.σ}
    (lookup : W.hostRef (.binding "window") s.world.state = some (.identity "window", middle))
    (missing : W.hostIn "window" key middle = none) (k : List Frame) (n : Nat) :
    run (n + 7) (.expr env (probe key), k) s =
      .unknown (.model s!"unsupported host in {key} in window")
        { s with world := { s.world with state := middle } } := by
  let t := { s with world := { s.world with state := middle } }
  have stop : observeHostIn "window" key t =
      .unknown (.model s!"unsupported host in {key} in window") t := by
    simp [t, observeHostIn, obj, worldAnswer, World.respond, missing]
    rw [String.append_assoc] <;> rfl
  rw [resolveWindow key env k s lookup (n+1)]
  change ((Next.over k <$> guarded (do give (.val (← observeHostIn "window" key)))) >>= run n) t = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stop] <;> rfl

/-- Enter the conditional, evaluate the seven-step probe, select a branch
and finish it. Throwing the message takes one more tick than the empty block. -/
def cost (reply : Bool) : Nat := if reply then 13 else 12

private theorem guardStep (obj : W.hostInObject "window" = true)
    (key message : String) (env : Env) (s : State W) (reply : Bool) (finish : W.σ)
    (answers : Answers W key s.world.state reply finish) (fuel : Nat) :
    execStmt fuel env (stmt key message) s =
      if fuel < cost reply then .fuel
      else if reply then .throw (.str message) { s with world := { s.world with state := finish } }
      else .ok .normal { s with world := { s.world with state := finish } } := by
  let k := [Frame.iteTest env (.throw (.str message)) (.block [])]
  match fuel with
  | 0 | 1 | 2 | 3 | 4 | 5 | 6 => cases reply <;> rfl
  | 7 =>
    obtain ⟨_, lookup, _⟩ := answers
    change (run (0 + 6) (.expr env (probe key), k) >>= Ret.flow?) s = _
    rw [M.bind_apply, resolveWindow key env k s lookup 0]
    cases reply <;> rfl
  | n+8 =>
    change (run (n + 7) (.expr env (probe key), k) >>= Ret.flow?) s = _
    rw [M.bind_apply, probe_ok obj key env s reply finish answers k n]
    match n with
    | 0 | 1 | 2 | 3 | 4 => cases reply <;> rfl
    | m+5 =>
      rw [ite_eq_right (by unfold cost; split <;> omega)]
      cases reply <;> rfl

/-- Execute one linked guard at every budget. A true reply bypasses the
whole suffix, even when the world cannot answer its requests. On false
the suffix starts in the state left by both host observations. -/
theorem run_guard (obj : W.hostInObject "window" = true)
    (fuel id : Nat) (key message : String) (env : Env)
    (rest : List LinkedUnit) (s : State W) {reply : Bool} {finish : W.σ}
    (answers : Answers W key s.world.state reply finish) :
    runUnits fuel ((id, stmt key message, env) :: rest) s =
      if fuel < cost reply then .fuel
      else if reply then .throw (.str message) { s with region := id + 1, world := { s.world with state := finish } }
      else runUnits fuel rest { s with region := 0, world := { s.world with state := finish } } := by
  rw [runUnits, M.bind_apply, inRegion_result,
    guardStep obj key message env { s with region := id + 1 } reply finish answers]
  by_cases short : fuel < cost reply <;> simp only [short, ↓reduceIte] <;> cases reply <;> rfl

end CoreJS.WindowGuard

end
