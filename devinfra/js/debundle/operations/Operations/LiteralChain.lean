module

public import Operations.Scalar.Frames

@[expose] public section

namespace EsmSplit.Approaches.Operations.LiteralChain

open CoreJS ScalarFrames

/-- An ordered list of actual linked literal writes. A repeated destination
is allowed: the later initializer determines that binding's final value. -/
inductive Writes : List LinkedUnit → Type where
  | nil : Writes []
  | cons (head : Write u) (tail : Writes us) : Writes (u :: us)

def check? : (us : List LinkedUnit) → Option (Writes us)
  | [] => some .nil
  | u :: us => return .cons (← Write.check? u) (← check? us)

def Writes.post {w : World} : {us : List LinkedUnit} → Writes us → State w → State w
  | _, .nil, s => s
  | _, .cons x xs, s => xs.post {s.assign x.cell x.value with region := 0}

theorem machine (xs : Writes us) (s : State w) (n : Nat) :
    Machine.runUnits n us s = if n < 4 ∧ us.isEmpty = false then .fuel else .ok () (xs.post s) := by
  induction xs generalizing s with
  | nil => simp [Writes.post]; rfl
  | @cons u tail x xs ih =>
    have append := OrderedRows.append (Machine.runUnits n (W := w)) (Machine.execStmt n) (fun _ _ => rfl) rfl
    change Machine.runUnits n ([u] ++ tail) s = _
    rw [append, M.bind_apply, x.machineStep]
    by_cases small : n < 4 <;> simp [small, ih, Writes.post]

end EsmSplit.Approaches.Operations.LiteralChain

end
