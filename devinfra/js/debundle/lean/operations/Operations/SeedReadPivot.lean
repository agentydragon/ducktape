module

public import Operations.MixedSeedPivot
public import Operations.LinkedPivotRead
public import Operations.MachineSchedule
public import EsmSplit.CoreJS.CellAssignment

public section

namespace EsmSplit.Approaches.Operations.SeedReadPivot

open CoreJS CoreJS.LinkedBehavior

abbrev reached (s : State World.probe) (c : Addr) (v : Float) : State World.probe :=
  MixedSeedPivot.reached s c v

/-- The three full installed rows, including the scopes used by the seed and
read. The certificate retains the budget computed at the initialized seed. -/
inductive Rows (s : State World.probe) : List LinkedUnit → List LinkedUnit → Prop where
  | swap {seed peer id : Nat} {writer reader env : Env} {x y name : Name} {v : Float}
      {c : Addr} {b : Binding} {data : RegExpData} {vs : List LinkedUnit}
      (write : writer.vars.lookup x = some c) (read : reader.vars.lookup y = some c)
      (cell : s.cellAt c = some b)
      (owned : localPivotOk (id, .decl .const name (.regexp data), env) = true)
      (frame : CheckedPivot s [(seed, .decl .const x (.num v), writer)] [(peer, .expr (.var y), reader)]
        (id, .decl .const name (.regexp data), env))
      (budget : MachineDeclaration.Budget (reached s c v) (id, .decl .const name (.regexp data), env))
      (target : MachineExchange.Ordered [(seed, .decl .const x (.num v), writer),
        (id, .decl .const name (.regexp data), env), (peer, .expr (.var y), reader)] vs) :
      Rows s [(seed, .decl .const x (.num v), writer), (peer, .expr (.var y), reader),
        (id, .decl .const name (.regexp data), env)] vs

inductive Window (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  | single (hit : Rows s us vs)
  | mixed (hit : MixedSeedPivot.Rows s us vs)

structure Checked (pair : CheckedProbePair p q) : Prop where
  initial : pair.before.ready = pair.after.ready
  exports : SameExports p q
  rows : Window pair.before.ready (unitsOf pair.before.linked) (unitsOf pair.after.linked)

private def rows? (s : State World.probe) (incoming : Thunk (Option (IncomingRegions s))) :
    (us vs : List LinkedUnit) → Option (PLift (Rows s us vs))
  | [(seed, .decl .const x (.num v), writer), (peer, .expr (.var y), reader),
      (id, .decl .const name (.regexp data), env)], vs => do
    let a : LinkedUnit := (seed, .decl .const x (.num v), writer)
    let b : LinkedUnit := (peer, .expr (.var y), reader)
    let p : LinkedUnit := (id, .decl .const name (.regexp data), env)
    let ⟨c, write⟩ ← (writer.vars.lookup x).attach
    if read : reader.vars.lookup y = some c then
      let ⟨_, cell⟩ ← (s.cellAt c).attach
      if owned : localPivotOk p then
        let ⟨frame⟩ ← (checkPivot s incoming [.ofUnit a] [.ofUnit b] p).toOption
        let budget ← MachineDeclaration.literalObject? (reached s c v) p
        let ⟨target⟩ ← (MachineExchange.checkOrdered [a,p,b] vs).toOption
        return ⟨.swap write read cell owned frame budget target⟩
      else none
    else none
  | _, _ => none

/-- Keep the published script and its prior exact refusal. The caller still
checks whether initializer swaps are allowed and whether a throw advances. -/
def check? (work : MachineFamily.Prepared p q) (steps : Option (List Nat))
    (incoming : Thunk (Option (IncomingRegions work.pair.before.ready))) :
    Option (PLift (Checked work.pair)) := do
  let ⟨initial⟩ ← work.initial
  let us := work.rows.before.full
  let vs := work.rows.after.full
  let mixed (plan : List Nat) : Option (PLift (Window work.pair.before.ready us vs)) :=
    (MixedSeedPivot.rows? work.pair.before.ready incoming plan us vs).map fun h => ⟨.mixed h.down⟩
  let ⟨rows⟩ : PLift (Window work.pair.before.ready us vs) ← match steps with
    | some [1] =>
      ((rows? work.pair.before.ready incoming us vs).map fun h => ⟨.single h.down⟩).orElse fun _ => mixed [1]
    | some plan => mixed plan
    | _ => none
  if exports : exportsMatchFrom work.pair.before work.pair.after then
    return ⟨initial, work.pair.sameExports exports,
      work.rows.before.all_eq.symm ▸ work.rows.after.all_eq.symm ▸ rows⟩
  else none

/-- Use the seed write to identify the reached machine state; all statements
get the same bound. Only the supplied two installed lists are related. -/
theorem Rows.machine (h : Rows s us vs) : MachineFamily.PrefixRuns (fun _ => True) s us vs := by
  cases h with
  | @swap seed peer id writer reader env x y name v c b data vs write read cell owned frame budget target =>
    intro w _ d n
    apply Eq.trans _ (congrFun (target.runs w n) _)
    have live : (reached s c v).cellAt c = some ⟨some (.num v), b.mutable⟩ := by
      change (s.assign c (.num v)).cellAt c = _
      rw [State.cellAt_assign_self, cell]
      rfl
    apply LinkedPivotRead.cross (worlds := fun _ => True) trivial d owned frame budget
      (MachineRegion.Operand.regexp data) read live (n+2) _ []
    intro mid run
    have put := SharedPrefix.literalWrite (s := linkState w d s) (id := seed) (kind := .const)
      (e := .num v) (by decide) write rfl n
    change ((CoreJS.inRegion seed (Machine.execStmt (n+2) writer (.decl .const x (.num v))) >>=
      fun _ => pure ()) (linkState w d s)) = .ok () mid at run
    rw [M.bind_apply, put] at run
    by_cases low : n < 2 <;> simp only [low, ↓reduceIte] at run <;> cases run
    rfl

theorem Window.machine (h : Window s us vs) : MachineFamily.PrefixRuns (fun _ => True) s us vs := by
  cases h with
  | single hit => exact hit.machine
  | mixed hit => exact hit.machine

end EsmSplit.Approaches.Operations.SeedReadPivot
end
