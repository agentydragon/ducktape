module

public import Operations.LinkedPivotRead

public section

namespace EsmSplit.Approaches.Operations.MachineReadSequence

open CoreJS

/-- Readers may have different spellings, scopes and region IDs. The resolved
address, not the spelling or the value alone, identifies the protected cell. -/
inductive Reads (c : Addr) : LinkedUnit → Prop where
  | lexical (id : Nat) (x : Name) (env : Env) :
      env.vars.lookup x = some c → Reads c (id, .expr (.var x), env)

abbrev Live (s : State w) (c : Addr) := ∃ v m, s.cellAt c = some ⟨some v, m⟩

private theorem cons_read (n : Nat) (reader : Reads c u) (live : Live s c) (suffix : List LinkedUnit) :
    Machine.runUnits n (u :: suffix) s =
      if n < 4 then .fuel else Machine.runUnits n suffix {s with region := 0} := by
  obtain ⟨id, x, env, bound⟩ := reader
  obtain ⟨v, m, cell⟩ := live
  rw [Machine.runUnits, M.bind_apply, LinkedPivotRead.discard bound cell]
  by_cases short : n < 4 <;> simp only [short, ↓reduceIte]

private theorem skip (n : Nat) (enough : ¬n < 4) (live : Live s c)
    (us suffix : List LinkedUnit) (readers : ∀ u ∈ us, Reads c u) :
    Machine.runUnits n (us ++ suffix) {s with region := 0} =
      Machine.runUnits n suffix {s with region := 0} := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    rw [List.cons_append, cons_read n (readers u List.mem_cons_self) (s := {s with region := 0}) live,
      ite_eq_right enough]
    exact ih fun r hr => readers r (List.mem_cons_of_mem _ hr)

/-- Every row gets the same fuel. Below four ticks the first read exhausts;
at four or more all reads finish and leave just the usual region reset. -/
theorem single (n : Nat) {r : LinkedUnit} {rs suffix : List LinkedUnit}
    (head : Reads c r) (rest : ∀ u ∈ rs, Reads c u) (live : Live s c) :
    Machine.runUnits n (r :: rs ++ suffix) s = Machine.runUnits n (r :: suffix) s := by
  rw [List.cons_append, cons_read n head live, cons_read n head live]
  split
  · rfl
  · exact skip n (by assumption) live rs suffix rest

/-- Lift the existing one-read exchange, with its fuel and abrupt-outcome
obligations, to a nonempty sequence. Only successful pivot execution needs
to leave the source live. Failed prefixes and abrupt pivots skip the suffix. -/
theorem cross (n : Nat) (pre suffix : List LinkedUnit) {initial : State w}
    {r pivot : LinkedUnit} {rs : List LinkedUnit}
    (head : Reads c r) (rest : ∀ u ∈ rs, Reads c u)
    (before : ∀ s, Machine.runUnits n pre initial = .ok () s → Live s c)
    (after : ∀ s, Machine.runUnits n pre initial = .ok () s → ∀ t,
      Machine.runUnits n [pivot] s = .ok () t → Live t c)
    (one : Machine.runUnits n (pre ++ r :: pivot :: suffix) initial =
      Machine.runUnits n (pre ++ pivot :: r :: suffix) initial) :
    Machine.runUnits n (pre ++ (r :: rs) ++ pivot :: suffix) initial =
      Machine.runUnits n (pre ++ pivot :: ((r :: rs) ++ suffix)) initial := by
  rw [List.append_assoc]
  refine Eq.trans (MachineExchange.afterPrefix n initial pre _ _ ?_) (one.trans ?_)
  · intro s ran
    exact single n head rest (before s ran)
  · apply MachineExchange.afterPrefix
    intro s ran
    symm
    change Machine.runUnits n ([pivot] ++ ((r :: rs) ++ suffix)) s =
      Machine.runUnits n ([pivot] ++ r :: suffix) s
    apply MachineExchange.afterPrefix
    intro t done_
    exact single n head rest (after s ran t done_)

/-- A local pivot cannot change an exterior cell. This discharges liveness
for the whole read sequence once, including when readers have different
linked environments. Only the low-fuel pivot outcomes still need a budget. -/
theorem crossLocal (n : Nat) (pre suffix : List LinkedUnit) {initial reached : State w}
    {r pivot : LinkedUnit} {rs : List LinkedUnit}
    (head : Reads c r) (rest : ∀ u ∈ rs, Reads c u)
    (here : ∀ mid, Machine.runUnits n pre initial = .ok () mid → mid = reached)
    (live : Live reached c) (away : c.region ≠ pivot.id + 1)
    (loc : Local (pivot.id + 1) R (Machine.execStmt n pivot.env pivot.stmt : M w Flow))
    (low : n < 4 → MachineReadWindow.step n pivot reached = .fuel ∨
      ∃ f t, MachineReadWindow.step n pivot reached = .ok f t) :
    Machine.runUnits n (pre ++ (r :: rs) ++ pivot :: suffix) initial =
      Machine.runUnits n (pre ++ pivot :: ((r :: rs) ++ suffix)) initial := by
  have keeps {f t} (ran : MachineReadWindow.step n pivot reached = .ok f t) :
      Live t c ∧ {t with region := 0} = t := by
    obtain ⟨H, C, rfl⟩ := loc.inRegion_put ran
    obtain ⟨v, m, cell⟩ := live
    refine ⟨⟨v, m, ?_⟩, rfl⟩
    change (reached.put _ H C).cellAt c = _
    rwa [State.cellAt_put, ite_eq_right away]
  apply cross n pre suffix head rest (fun s ran => here s ran ▸ live)
  · intro s ran t done_
    rw [here s ran] at done_
    change ((MachineReadWindow.step n pivot >>= fun _ => pure ()) reached) = .ok () t at done_
    obtain ⟨_, _, ok, last⟩ := bind_ok done_
    cases last
    exact (keeps ok).1
  · obtain ⟨id, x, env, bound⟩ := head
    obtain ⟨v, m, cell⟩ := live
    apply MachineReadWindow.cross n 4 pre suffix _ _ here (LinkedPivotRead.discard bound cell id n) _ low
    intro f t ok
    obtain ⟨⟨value, mutable, current⟩, root⟩ := keeps ok
    simpa only [root] using LinkedPivotRead.discard bound current id n

/-- Discarding the leading number in a comma expression takes three steps.
This preserves the saved continuation, even if the operand itself stops. -/
theorem numberPad (env : Env) (k : Float) (e : Expr) (ks : List Machine.Frame) (n : Nat) :
    (Machine.run (n + 3) (.expr env (.seq (.num k) e), ks) : M w Machine.Ret) =
      Machine.run n (.expr env e, ks) := by rfl

theorem paddedDiscard {s : State w} {env : Env} {x : Name} {c : Addr} {v : Val} {m : Bool}
    (bound : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some v, m⟩) (k : Float) (id n : Nat) :
    inRegion id (Machine.execStmt n env (.expr (.seq (.num k) (.var x)))) s =
      if n < 7 then .fuel else .ok .normal {s with region := 0} := by
  match n with
  | 0 | 1 | 2 | 3 => rfl
  | n+4 =>
    change inRegion id (Machine.execStmt (n+1) env (.expr (.var x))) s = _
    rw [LinkedPivotRead.discard bound live]
    have h : n + 4 < 7 ↔ n + 1 < 4 := by omega
    simp only [h]

end EsmSplit.Approaches.Operations.MachineReadSequence
end
