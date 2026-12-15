module

public import Operations.OrderedMachine
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.LinkedPivotCheck

public section

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {w : World}

theorem append (fuel : Nat) (pre tail : List LinkedUnit) :
    (Machine.runUnits true fuel (pre ++ tail) : M w Unit) =
      (Machine.runUnits true fuel pre >>= fun _ => Machine.runUnits true fuel tail) := by
  induction pre with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.cons_append, Machine.runUnits, ih, bind_assoc]

/-- The unit always initializes a single cell. In particular, it cannot
invoke code, enqueue a job or inspect an earlier suspended activation. -/
structure Write (u : LinkedUnit) where
  cell : Addr
  value : Val
  step : ∀ (w : World) n (s : State w),
    inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) s =
      .ok .normal {s.assign cell value with region := 0}

private def write? : (u : LinkedUnit) → Option (Write u)
  | (id, .decl kind x e, env) => do
    if lexical : kind ≠ .var then
      match lit : e.literalValue?, dest : env.vars.lookup x with
      | some v, some a =>
        return ⟨a, v, by
          intro w n s
          simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env, OrderedMachine.literal lit]
          cases kind with
          | var => contradiction
          | let_ | «const» =>
            change inRegion id ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>=
              Machine.run true (n+5) >>= Ret.flow?) s = _
            simp only [initVar, dest]
            rfl⟩
      | _, _ => none
    else none
  | _ => none

/-- Only the two exchanged units have to be total. The surrounding
schedule can suspend, throw, stop or leave work in the FIFO. -/
theorem commute {a b : LinkedUnit} (x : Write a) (y : Write b) (different : x.cell ≠ y.cell)
    (pre tail : List LinkedUnit) (n : Nat) :
    (Machine.runUnits true (n+8) (pre ++ a :: b :: tail) : M w Unit) =
      Machine.runUnits true (n+8) (pre ++ b :: a :: tail) := by
  rw [append, append]
  apply M.bind_congr rfl
  intro _
  funext s
  obtain ⟨i, first, left⟩ := a
  obtain ⟨j, second, right⟩ := b
  have one := x.step w n
  have two := y.step w n
  simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at one two
  simp only [Machine.runUnits, M.bind_apply, one, two]
  exact congrArg (Machine.runUnits true (n+8) tail)
    (congrArg (fun t : State w => {t with region := 0}) (s.assign_comm _ _ _ _ different))

abbrev EqualRuns (us vs : List LinkedUnit) :=
  ∀ (w : World) n, (Machine.runUnits true (n+8) us : M w Unit) = Machine.runUnits true (n+8) vs

private def replay (us : List LinkedUnit) :
    List Nat → Option (Σ out : List LinkedUnit, PLift (EqualRuns us out))
  | [] => some ⟨us, ⟨fun _ _ => rfl⟩⟩
  | index :: rest => do
    match split : us.drop index with
    | a :: b :: tail =>
      let x ← write? a
      let y ← write? b
      if different : x.cell ≠ y.cell then
        let ⟨out, ⟨more⟩⟩ ← replay (us.take index ++ b :: a :: tail) rest
        return ⟨out, ⟨by
          intro w n
          refine Eq.trans ?_ (more w n)
          have cut := List.take_append_drop index us
          rw [split] at cut
          exact (congrArg (Machine.runUnits true (W := w) (n+8)) cut.symm).trans
            (commute x y different _ _ n)⟩⟩
      else none
    | _ => none

/-- Reuse the schedule planner's adjacent exchanges. Recheck the resulting
linked statements, including their captures, against the actual candidate. -/
def check? (us vs : List LinkedUnit) : Option (PLift (EqualRuns us vs)) := do
  let script ← ExactProjectedSwap.exchanges (us.map (·.id)) 0 (vs.map (·.id))
  let ⟨out, ⟨steps⟩⟩ ← replay us script
  let ⟨same⟩ ← sameUnits? out vs
  if ok : OrderedMachine.compatible out vs then
    return ⟨fun w n => (steps w n).trans (OrderedMachine.run_same same ok n)⟩
  else none

end EsmSplit.Approaches.Operations.MachineExchange
