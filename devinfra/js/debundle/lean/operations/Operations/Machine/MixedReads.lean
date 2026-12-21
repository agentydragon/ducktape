module

public import Operations.Machine.ReadSequence
public import Operations.Machine.Discard

public section

namespace EsmSplit.Approaches.Operations.MachineMixedReads

open CoreJS
open MachineReadSequence (Live)

/-- Each discarded primitive adds its own cost to a read of the same cell. -/
inductive Reads (c : Addr) : LinkedUnit → Prop where
  | bare (id : Nat) (x : Name) (env : Env) :
      env.vars.lookup x = some c → Reads c (id, .expr (.var x), env)
  | seq {id : Nat} {env : Env} {a e : Expr} {v : Val} :
      a.literalValue? = some v → MachineScope.enters e = true →
      Reads c (id, .expr e, env) → Reads c (id, .expr (.seq a e), env)

private def readCost : Expr → Nat
  | .seq _ e => readCost e + 3
  | _ => 4

def cost (u : LinkedUnit) : Nat :=
  match u.stmt with
  | .expr e => readCost e
  | _ => 0

def budget : List LinkedUnit → Nat
  | [] => 0
  | u :: us => max (cost u) (budget us)

private theorem one (n : Nat) (r : Reads c u) (live : Live s c) (suffix : List LinkedUnit) :
    Machine.runUnits n (u :: suffix) s =
      if n < cost u then .fuel else Machine.runUnits n suffix {s with region := 0} := by
  have step : MachineReadWindow.step n u s =
      if n < cost u then .fuel else .ok .normal {s with region := 0} := by
    induction r generalizing n with
    | bare id x env h =>
      obtain ⟨v, m, cell⟩ := live
      exact LinkedPivotRead.discard h cell id n
    | @seq id env a e v hit enters _ ih =>
      match n with
      | 0 | 1 | 2 => rfl
      | n+3 =>
        change inRegion id (Machine.execStmt (n+3) env (.expr (.seq a e))) s =
          if n+3 < readCost e + 3 then _ else _
        simp only [Discard.statement hit enters, Nat.add_lt_add_iff_right]
        exact ih n
  change ((MachineReadWindow.step n u >>= fun _ => Machine.runUnits n suffix) s) = _
  rw [M.bind_apply, step]
  by_cases h : n < cost u <;> simp only [h, ↓reduceIte]

private theorem join {α : Type} (a b : α) (n p q : Nat) :
    (if n < p then a else if n < q then a else b) = if n < max p q then a else b := by
  have h : n < max p q ↔ n < p ∨ n < q := by omega
  by_cases hp : n < p <;> simp [h, hp]

private theorem atRoot (n : Nat) (live : Live s c) (us suffix : List LinkedUnit)
    (all : ∀ u ∈ us, Reads c u) :
    Machine.runUnits n (us ++ suffix) {s with region := 0} =
      if n < budget us then .fuel else Machine.runUnits n suffix {s with region := 0} := by
  induction us with
  | nil => simp [budget]
  | cons u us ih =>
    rw [List.cons_append, one n (all u List.mem_cons_self) (s := {s with region := 0}) live]
    rw [ih (fun t ht => all t (List.mem_cons_of_mem _ ht))]
    exact join ..

/-- A later padded read can exhaust after the head finished. The maximum,
rather than the first row's budget, decides whether the suffix is reached. -/
theorem run (n : Nat) (live : Live s c) (head : Reads c r) (rest : ∀ u ∈ rs, Reads c u)
    (suffix : List LinkedUnit) :
    Machine.runUnits n ((r :: rs) ++ suffix) s =
      if n < budget (r :: rs) then .fuel else Machine.runUnits n suffix {s with region := 0} := by
  rw [List.cons_append, one n head live, atRoot n live rs suffix rest]
  exact join ..

/-- Cross a local pivot using the budget of the entire window. At smaller
bounds the pivot must either return or exhaust; otherwise pivot-first can
expose an abrupt outcome before a later padded read has finished. -/
theorem crossLocal (n : Nat) (pre suffix : List LinkedUnit) {initial reached : State w}
    {r pivot : LinkedUnit} {rs : List LinkedUnit}
    (head : Reads c r) (rest : ∀ u ∈ rs, Reads c u)
    (here : ∀ mid, Machine.runUnits n pre initial = .ok () mid → mid = reached)
    (live : Live reached c) (away : c.region ≠ pivot.id + 1)
    (loc : Local (pivot.id + 1) R (Machine.execStmt n pivot.env pivot.stmt : M w Flow))
    (low : n < budget (r :: rs) → MachineReadWindow.step n pivot reached = .fuel ∨
      ∃ f t, MachineReadWindow.step n pivot reached = .ok f t) :
    Machine.runUnits n (pre ++ (r :: rs) ++ pivot :: suffix) initial =
      Machine.runUnits n (pre ++ pivot :: ((r :: rs) ++ suffix)) initial := by
  rw [List.append_assoc]
  apply MachineExchange.afterPrefix
  intro mid ran
  rw [here mid ran, run n live head rest]
  have after {f t} (ok : MachineReadWindow.step n pivot reached = .ok f t) :
      Machine.runUnits n ((r :: rs) ++ suffix) t =
        if n < budget (r :: rs) then .fuel else Machine.runUnits n suffix t := by
    obtain ⟨H, C, rfl⟩ := loc.inRegion_put ok
    obtain ⟨v, m, cell⟩ := live
    have keep : (reached.put (pivot.id+1) H C).cellAt c = some ⟨some v, m⟩ := by
      rwa [State.cellAt_put, ite_eq_right away]
    exact run n ⟨v, m, keep⟩ head rest suffix
  change (if n < budget (r :: rs) then .fuel else
      (MachineReadWindow.step n pivot >>= fun _ => Machine.runUnits n suffix) {reached with region := 0}) =
    ((MachineReadWindow.step n pivot >>= fun _ => Machine.runUnits n ((r :: rs) ++ suffix)) reached)
  have reset : MachineReadWindow.step n pivot {reached with region := 0} = MachineReadWindow.step n pivot reached := rfl
  by_cases short : n < budget (r :: rs)
  · rcases low short with exhausted | ⟨f, t, ok⟩
    · simp only [M.bind_apply, short, ↓reduceIte, exhausted]
    · simp only [M.bind_apply, short, ↓reduceIte, ok, after ok]
  · simp only [M.bind_apply, short, ↓reduceIte, reset]
    cases result : MachineReadWindow.step n pivot reached with
    | ok f t => simp only [after result, short, ↓reduceIte]
    | _ => rfl

end EsmSplit.Approaches.Operations.MachineMixedReads
end
