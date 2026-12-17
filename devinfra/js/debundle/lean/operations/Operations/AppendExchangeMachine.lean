module

public import Operations.MachineAdvance
public import Operations.MachinePrefix
public import Operations.MachineSegments
public import EsmSplit.CoreJS.AppendExchange
public import EsmSplit.CoreJS.ExchangeScript

public section

namespace EsmSplit.Approaches.Operations.AppendExchangeMachine

open CoreJS CoreJS.LinkedBehavior

abbrev Stopped (s : State World.probe) (pre : List LinkedUnit) :=
  ∀ w d fuel t, Machine.runUnits fuel pre (linkState w d s) ≠ .ok () t

/-- A TDZ read throws into a declaration frame, which cannot catch it.
The world can allocate its native error object; preserve the entire result. -/
private theorem tdz {w : World} {s : State w} {env : Env} {x : Name} {c : Addr} {m : Bool}
    (bound : env.vars.lookup x = some c) (empty : s.cellAt c = some ⟨none, m⟩)
    (kind : DeclKind) (y : Name) (fuel : Nat) (f : Flow) (t : State w) :
    Machine.execStmt fuel env (.decl kind y (.var x)) s ≠ .ok f t := by
  match fuel with
  | 0 | 1 => intro eq; cases eq
  | n+2 =>
    change (((Machine.Next.over [.declStmt env kind y] <$> Machine.guarded
      (readVar env x >>= fun v => Machine.give (.val v))) >>= Machine.run n) >>= Machine.Ret.flow?) s ≠ _
    rw [MachineScope.advance_bind, M.bind_apply]
    have impossible (v : Val) (u : State w) : readVar env x s ≠ .ok v u := by
      simp only [readVar, bound, M.bind_apply, getState, empty]
      exact Error.raiseNative_ne_ok _ _ _ _ _
    cases read : readVar env x s with
    | ok v u => exact (impossible v u read).elim
    | throw err u =>
      simp only [M.bind_apply, attempt, read]
      match n with
      | 0 | 1 | _+2 => intro h; cases h
    | _ => simp only [M.bind_apply, attempt, read]; intro h; cases h

/-- A failure in the first row prevents both placements. -/
private def stopped? (s : State World.probe) : (pre : List LinkedUnit) → Option (PLift (Stopped s pre))
  | (id, .decl kind y (.var x), env) :: us => do
    let some c := (env.vars.lookup x).attach | none
    match live : s.cellAt c.val with
    | some ⟨none, _⟩ => return ⟨by
      intro w d fuel t
      rw [Machine.runUnits, M.bind_apply]
      cases ran : CoreJS.inRegion id (Machine.execStmt fuel env (.decl kind y (.var x))) (linkState w d s) with
      | ok f mid =>
        obtain ⟨u, hit, _⟩ := inRegion_ok_state ran
        exact (tdz (s := {linkState w d s with region := id+1}) c.property live kind y fuel f u hit).elim
      | _ => intro h; cases h⟩
    | _ => none
  | _ => none

/-- A successful placement records the actual machine prefix, both writes,
and the common post-state. A stopped prefix provides no fictitious write. -/
inductive Placement (s : State World.probe) (pre : List LinkedUnit) (u v : LinkedUnit) : Prop where
  | blocked (stopped : Stopped s pre) : Placement s pre u v
  | reached (prefixRun : MachinePrefix.PrefixBudget s pre)
      (left : MachinePrefix.PrefixBudget prefixRun.next [u,v])
      (right : MachinePrefix.PrefixBudget prefixRun.next [v,u])
      (joined : left.next = right.next) (cost : left.threshold = right.threshold)
      {c val} (before : MachineStringAppend.Resolved prefixRun.next u c val)
      (peer : MachineDeclaration.Budget prefixRun.next v)
      (after : MachineStringAppend.Resolved peer.next u c val) : Placement s pre u v

theorem Placement.runs {s pre u v} (h : Placement s pre u v) (tail : List LinkedUnit) (w d fuel) :
    Machine.runUnits fuel (pre ++ u :: v :: tail) (linkState w d s) =
      Machine.runUnits fuel (pre ++ v :: u :: tail) (linkState w d s) := by
  apply MachineExchange.afterPrefix
  intro mid ran
  cases h with
  | blocked stopped => exact (stopped w d fuel mid ran).elim
  | reached prefixRun left right joined cost _ _ _ =>
    have hit := prefixRun.run fuel w d
    rw [ran] at hit
    split at hit
    · contradiction
    obtain rfl := (Res.ok.inj hit).2
    change Machine.runUnits fuel ([u,v] ++ tail) _ = Machine.runUnits fuel ([v,u] ++ tail) _
    rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply,
      left.run, right.run, cost, joined]

private def budget {s u} (write : MachineStringAppend.Write s u) : MachineDeclaration.Budget s u :=
  ⟨8, {s.assign write.cell write.value with region := 0}, fun fuel w _ d => write.run (linkState w d s) rfl fuel⟩

/-- Machine placement for a recognized crossing. The prefix or the peer
may require an operation outside the machine budget checker; return none then. -/
def place? (s : State World.probe) (pre : List LinkedUnit) (u v : LinkedUnit)
    (_cert : AppendExchange.Certificate s pre u v) : Option (PLift (Placement s pre u v)) := do
  if let some ⟨stopped⟩ := stopped? s pre then return ⟨.blocked stopped⟩
  let start ← MachinePrefix.prefixBudget? s pre
  let write ← MachineStringAppend.write? start.next u
  let first := budget write
  let peer ← MachineDeclaration.function? start.next v
  let moved ← MachineDeclaration.function? first.next v
  let last ← MachineStringAppend.write? peer.next u
  let left := MachinePrefix.PrefixBudget.prepend first
    (MachinePrefix.PrefixBudget.prepend moved (.empty moved.next))
  let right := MachinePrefix.PrefixBudget.prepend peer
    (MachinePrefix.PrefixBudget.prepend (budget last) (.empty (budget last).next))
  let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
  let ⟨same⟩ ← StateMatch.probe left.next right.next
  if sameWrite : last.cell = write.cell ∧ last.value = write.value then
    return ⟨.reached start left right same cost write.resolved peer (sameWrite.1 ▸ sameWrite.2 ▸ last.resolved)⟩
  else none

/-- Apply the witnessed crossing at its proposed position, including the
unchanged suffix and the scope check against the requested target. -/
def checkAt? (s : State World.probe) (us vs : List LinkedUnit) (index : Nat) :
    Option (PLift (∀ w d n, Machine.runUnits (n+2) us (linkState w d s) =
      Machine.runUnits (n+2) vs (linkState w d s))) := do
  let cut ← ExchangeScript.position? us index
  let ⟨cert⟩ ← AppendExchange.check? s cut.pre cut.left cut.right
  let ⟨placement⟩ ← place? s cut.pre cut.left cut.right cert
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered (cut.pre ++ cut.right :: cut.left :: cut.tail) vs).toOption
  return ⟨fun w d n => by
    rw [cut.split]
    exact (placement.runs cut.tail w d (n+2)).trans (congrFun (ordered.runs w n) _)⟩

end EsmSplit.Approaches.Operations.AppendExchangeMachine

end
