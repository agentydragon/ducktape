module

public import Operations.ScalarFrames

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

private theorem exactRun (run : List LinkedUnit → M w Unit)
    (empty : run [] = pure ()) (append : ∀ a b, run (a ++ b) = (run a >>= fun _ => run b))
    (n cost : Nat) (step : ∀ {u} (x : Write u) (s : State w), run [u] s =
      if n < cost then .fuel else .ok () {s.assign x.cell x.value with region := 0})
    (xs : Writes us) (s : State w) :
    run us s = if n < cost ∧ us.isEmpty = false then .fuel else .ok () (xs.post s) := by
  induction xs generalizing s with
  | nil => rw [empty]; simp [Writes.post]; rfl
  | @cons u tail x xs ih =>
    change run ([u] ++ tail) s = _
    rw [append, M.bind_apply, step x]
    by_cases small : n < cost <;> simp [small, ih, Writes.post]

theorem evaluator (xs : Writes us) (s : State w) (n : Nat) :
    runUnits n us s = if n < 2 ∧ us.isEmpty = false then .fuel else .ok () (xs.post s) :=
  exactRun (runUnits n) rfl (OrderedRows.append _ (execStmt n) (fun _ _ => rfl) rfl)
    n 2 (fun x => x.evalStep w n) xs s

theorem machine (xs : Writes us) (s : State w) (n : Nat) :
    Machine.runUnits n us s = if n < 4 ∧ us.isEmpty = false then .fuel else .ok () (xs.post s) :=
  exactRun (Machine.runUnits n) rfl (OrderedRows.append _ (Machine.execStmt n) (fun _ _ => rfl) rfl)
    n 4 (fun x => x.machineStep w n) xs s

end EsmSplit.Approaches.Operations.LiteralChain

end
