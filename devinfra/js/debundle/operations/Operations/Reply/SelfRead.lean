module

public import Operations.Machine.CallBoundary
public import EsmSplit.CoreJS.BindingUpdate

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineCallBoundary.SelfRead

open CoreJS CoreJS.Machine

variable {w : World} {p : Program} {d : Display} {n : Nat} {chosen : Bool}

/-- A computed host callee followed by a conditional read of the
destination of the still-running initializer. -/
def declaration (op test dest : Name) (unused : Expr) : Stmt :=
  .decl .const dest (.call (.cond (.bool true) (.host op) unused)
    [.cond (.var test) (.var dest) (.bool false)])

/-- The first dispatch has returned. The next statement tests that very
binding, even if the two linked environments use different local names. -/
structure Site (c : Cut p w d (n+17)) (chosen : Bool) where
  returned : State w
  ok : c.request.dispatch c.request.state = .ok (.bool chosen) returned
  reply : Addr
  bind : c.request.env.vars.lookup c.request.dest = some reply
  fresh : returned.cellAt reply = some ⟨none, false⟩
  id : Nat
  env : Env
  op : Name
  test : Name
  dest : Name
  unused : Expr
  rest : List LinkedUnit
  shape : c.segment.rest = (id, declaration op test dest unused, env) :: rest
  lookup : env.vars.lookup test = some reply

variable {c : Cut p w d (n+17)}

/-- Bind the reply in the returned store and enter the new unit's region. -/
def Site.start (a : Site c chosen) : State w :=
  {a.returned.assign a.reply (.bool chosen) with region := a.id + 1}

private theorem Site.testValue (a : Site c chosen) :
    readVar a.env a.test a.start = .ok (.bool chosen) a.start := by
  have value : a.start.cellAt a.reply = some ⟨some (.bool chosen), false⟩ := by
    change (a.returned.assign a.reply (.bool chosen)).cellAt a.reply = _
    rw [State.cellAt_assign_self, a.fresh]
    rfl
  simp only [readVar, a.lookup, M.bind_apply, getState, value]
  rfl

/-- Eleven transitions take the computed callee and the test through
ConditionalExpression. Neither branch has run at this point. -/
private theorem Site.branch (a : Site c chosen) :
    Machine.execStmt (n+19) a.env (declaration a.op a.test a.dest a.unused) a.start =
      (Machine.run (n+8) (.expr a.env (if chosen then .var a.dest else .bool false),
        [.argHead a.env false [], .callArgs (.host a.op) .undef, .declStmt a.env .const a.dest])
        >>= Ret.flow?) a.start := by
  let k := [Frame.condTest a.env (.var a.dest) (.bool false), .argHead a.env false [],
    .callArgs (.host a.op) .undef, .declStmt a.env .const a.dest]
  change ((Machine.Next.over k <$> guarded (do give (.val (← readVar a.env a.test)))) >>=
    Machine.run (n+9) >>= Ret.flow?) a.start = _
  simp only [M.bind_apply, SharedPrefix.value_ok a.testValue]
  cases chosen <;> rfl

private theorem Site.before (a : Site c chosen) :
    beforeJobs w d (n+19) p =
      (do
        let _ ← Machine.execStmt (n+19) a.env (declaration a.op a.test a.dest a.unused)
        modifyState fun t => {t with region := 0}
        Machine.runUnits (n+19) a.rest) a.start := by
  rw [c.before]
  have ok := a.ok
  have bind := a.bind
  simp only [Cut.request] at ok bind
  simp only [Cut.resume, Segment.resume, a.shape, Machine.runUnits, CoreJS.inRegion, bind_assoc, pure_bind]
  simp only [M.bind_apply, ok, initVar, bind, setCell, modifyState]
  rfl

/-- The false branch reaches the real dispatch with its original store
and budget. It needs no lookup or read premise for the masked operand. -/
theorem Site.masked (a : Site c false) :
    beforeJobs w d (n+19) p =
      (do
        let v ← Machine.call (n+3) (.host a.op) .undef [.bool false]
        initVar a.env a.dest v
        modifyState fun t => {t with region := 0}
        Machine.runUnits (n+19) a.rest) a.start := by
  have hit : Machine.execStmt (n+19) a.env (declaration a.op a.test a.dest a.unused) a.start =
      (Machine.call (n+3) (.host a.op) .undef [.bool false] >>= fun v =>
        initVar a.env a.dest v >>= fun _ => pure .normal) a.start := by
    rw [a.branch]
    exact congrFun (MachineSites.applyCall a.env a.dest
      (Machine.call (n+3) (.host a.op) .undef [.bool false]) n) a.start
  rw [a.before]
  simp only [M.bind_apply, hit]
  cases Machine.call (n+3) (.host a.op) .undef [.bool false] a.start with
  | ok v t =>
    simp only
    cases initVar a.env a.dest v t <;> rfl
  | _ => rfl

/-- In an opaque-error world, selecting the uninitialized cell throws
before dispatch. All prior writes and the pending queue survive. -/
theorem Site.selected (a : Site c true) {cell : Addr}
    (realm : w.errorRealm = none) (address : a.env.vars.lookup a.dest = some cell)
    (apart : cell ≠ a.reply) (pending : a.returned.cellAt cell = some ⟨none, false⟩) :
    let reason := Val.error .reference s!"cannot access '{a.dest}' before initialization"
    beforeJobs w d (n+19) p = .throw reason a.start ∧
    Machine.runProgram w d (n+19) p = .throw reason a.start := by
  have empty : a.start.cellAt cell = some ⟨none, false⟩ :=
    (a.returned.cellAt_assign_other a.reply (.bool true) cell apart).trans pending
  have failed : readVar a.env a.dest a.start =
      .throw (.error .reference s!"cannot access '{a.dest}' before initialization") a.start := by
    simp only [readVar, address, M.bind_apply, getState, empty, Error.raiseNative, realm]
    rfl
  have hit : Machine.execStmt (n+19) a.env (declaration a.op a.test a.dest a.unused) a.start =
      .throw (.error .reference s!"cannot access '{a.dest}' before initialization") a.start := by
    rw [a.branch]
    let k := [Frame.argHead a.env false [], .callArgs (.host a.op) .undef, .declStmt a.env .const a.dest]
    change ((Machine.Next.over k <$> guarded (do give (.val (← readVar a.env a.dest)))) >>=
      Machine.run (n+7) >>= Ret.flow?) a.start = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, failed]
    rfl
  rw [MachineCheckpoint.finish, a.before]
  simp only [M.bind_apply, hit]
  exact ⟨trivial, rfl⟩

end EsmSplit.Approaches.Operations.MachineCallBoundary.SelfRead

end
