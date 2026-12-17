module

public import Operations.MachineExchange
public import Operations.MachineIntrinsicBudget
public import Operations.MachineSchedule

public section

namespace EsmSplit.Approaches.Operations.MachineCapture

open CoreJS CoreJS.LinkedBehavior

structure PairBudget (ps : List HostPromise) (s : State World.probe) (a b : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, HostPromise.Worlds ps w → ∀ d,
    Machine.runUnits fuel [a,b] (linkState w d s) =
      if fuel < threshold then .fuel else .ok () (linkState w d next)

@[expose] def pair {ps : List HostPromise} {s : State World.probe} {a b : LinkedUnit}
    (left : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s a)
    (right : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) left.next b) :
    PairBudget ps s a b :=
  ⟨max left.threshold right.threshold, right.next, by
    intro fuel w hw d
    rw [MachinePrefix.runCons a [b] (left.run fuel w hw d)]
    by_cases short : fuel < left.threshold
    · rw [ite_eq_left short, ite_eq_left (show fuel < max left.threshold right.threshold by omega)]
    · rw [ite_eq_right short, MachinePrefix.runCons b [] (right.run fuel w hw d)]
      by_cases late : fuel < right.threshold
      · rw [ite_eq_left late, ite_eq_left (show fuel < max left.threshold right.threshold by omega)]
      · rw [ite_eq_right late, ite_eq_right (show ¬ fuel < max left.threshold right.threshold by omega)]
        rfl⟩

/-- The descriptor and target cells from the capture-first execution.
The recursive evaluator can reuse this witness without resolving the read again. -/
inductive First (ps : List HostPromise) (s : State World.probe) : LinkedUnit → LinkedUnit → Prop where
  | read {i j : Nat} {env scope : Env} {x y : Name} {kind : DeclKind} {e : Expr} {rhs : Expr} {value : Val} {dest : Addr}
      (capture : MachineIntrinsicBudget.Capture ps s i env x e kind)
      (literal : rhs.literalValue? = some value) (marker : scope.vars.lookup y = some dest) (apart : capture.dest ≠ dest) :
      First ps s (i, .decl kind x e, env) (j, .decl .const y rhs, scope)

/-- Reuse the audit's admitted read in each world. The only possible
binding read is the var destination; the literal has no inputs. -/
private theorem exchange {ps s} {i j : Nat} {env scope : Env} {x y : Name} {kind : DeclKind}
    {e rhs : Expr} {value : Val} {dest : Addr}
    (capture : MachineIntrinsicBudget.Capture ps s i env x e kind)
    (primitive : (capture.source.value matches .obj _) = false)
    (literal : rhs.literalValue? = some value) (marker : scope.vars.lookup y = some dest)
    (apart : capture.dest ≠ dest) :
    ∀ w, HostPromise.Worlds ps w → ∀ d fuel,
      Machine.runUnits fuel [(i, .decl kind x e, env), (j, .decl .const y rhs, scope)] (linkState w d s) =
        Machine.runUnits fuel [(j, .decl .const y rhs, scope), (i, .decl kind x e, env)] (linkState w d s) := by
  apply MachineExchange.commuteFramedFor
  intro w hw d
  let read : MachineProjection.Projection (linkState w d s) env e :=
    ⟨[], capture.source.value, capture.source.cost, fun t _ _ =>
      capture.source.read w (HostPromise.intrinsics_worlds hw) t env⟩
  let lit : MachineProjection.Projection (linkState w d s) scope rhs :=
    ⟨[], value, 1, fun _ _ _ => MachineProjection.Reads.literal literal⟩
  have live : kind = .var → ∃ old, (linkState w d s).cellAt capture.dest = some ⟨some old, true⟩ := by
    cases capture.access with
    | var cell => exact fun _ => ⟨_, cell⟩
    | lexical lex _ => exact fun h => (lex h).elim
  refine ⟨MachineExchange.Framed.declaration read capture.bound live ?_,
    MachineExchange.Framed.declaration lit marker (by simp) ?_, ?_⟩
  · intro a h
    change capture.source.value = .obj a at h
    rw [h] at primitive
    contradiction
  · exact fun a h => (MachineExchange.literalPrimitive literal a h).elim
  · exact ⟨apart, by
      change dest ∉ (if kind == .var then [capture.dest] else [])
      split <;> simp [Ne.symm apart], by
      change capture.dest ∉ ([] : List Addr)
      simp⟩

private def captureFirst? (ps : List HostPromise) (s : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (First ps s a b ∧ ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) [a,b] (linkState w d s) = Machine.runUnits (n+2) [b,a] (linkState w d s)))
  | (i, .decl kind x e, env), (j, .decl .const y rhs, scope) => do
    let ⟨_, literal⟩ ← rhs.literalValue?.attach
    let capture ← MachineIntrinsicBudget.capture? ps s i env x e kind
    let some dest := (scope.vars.lookup y).attach | none
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ dest.val)) | none
    guard (s.cellAt dest.val).isSome
    if primitive : (capture.source.value matches .obj _) = false then
      return ⟨⟨.read capture literal dest.property apart, fun w hw d n =>
        exchange (j := j) capture primitive literal dest.property apart w hw d (n+2)⟩⟩
    else none
  | _, _ => none

structure Comparison (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b, us = [a,b] ∧ (First ps s a b ∨ First ps s b a) ∧ SameUnits [b,a] vs
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

def compared? (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Option (PLift (Comparison ps s us vs))
  | [a,b], vs => do
    let ⟨⟨seen, swapped⟩⟩ ← (show Option (PLift ((First ps s a b ∨ First ps s b a) ∧
        ∀ w, HostPromise.Worlds ps w → ∀ d n, Machine.runUnits (n+2) [a,b] (linkState w d s) =
          Machine.runUnits (n+2) [b,a] (linkState w d s))) from do
      if let some ⟨⟨first, ran⟩⟩ := captureFirst? ps s a b then return ⟨⟨Or.inl first, ran⟩⟩
      let ⟨⟨back, ran⟩⟩ ← captureFirst? ps s b a
      return ⟨⟨Or.inr back, fun w hw d n => (ran w hw d n).symm⟩⟩)
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] vs).toOption
    return ⟨⟨⟨a, b, rfl, seen, ordered.same⟩, fun w hw d n =>
      (swapped w hw d n).trans (congrFun (ordered.runs w n) _)⟩⟩
  | _, _ => none

/-- The common lexical prefix can exhaust the fuel. On success, the
comparison must check the destination in its actual post-state. -/
inductive Prefixed (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | intro {pre other us vs : List LinkedUnit}
      (ordered : MachineExchange.Ordered pre other)
      (budget : MachinePrefix.LexicalBudget s pre)
      (tail : Comparison ps budget.next us vs) :
      Prefixed ps s (pre ++ us) (other ++ vs)

theorem Prefixed.machine {ps s us vs} (rows : Prefixed ps s us vs) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s) := by
  cases rows with
  | intro ordered budget tail =>
    intro w hw d n
    rw [MachineExchange.append, MachineExchange.append, ← ordered.runs w n, M.bind_apply,
      M.bind_apply, budget.run]
    by_cases short : n+2 < budget.threshold
    · rw [ite_eq_left short]
    · rw [ite_eq_right short]
      exact tail.machine w hw d n

def prefixed? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (Prefixed ps s us vs)) := do
  let cut := us.length - 2
  guard (cut > 0)
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered (us.take cut) (vs.take cut)).toOption
  let budget ← MachinePrefix.lexicalBudget? s (us.take cut)
  let ⟨tail⟩ ← compared? ps budget.next
    (us.drop cut) (vs.drop cut)
  return ⟨by simpa only [List.take_append_drop] using Prefixed.intro ordered budget tail⟩

/-- Startup requires only the machine half of the comparison. -/
def compare? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s))) :=
  (compared? ps s us vs).map fun h => ⟨h.down.machine⟩

/-- A property read cannot be the literal marker. Hence either orientation
of an accepted pair must carry the actual capture, even for two consts. -/
theorem Comparison.capture {ps : List HostPromise} {s : State World.probe}
    {us vs : List LinkedUnit} {i j : Nat} {env scope : Env} {x y : Name} {kind : DeclKind}
    {e rhs : Expr} (seen : Comparison ps s us vs) (notLiteral : e.literalValue? = none)
    (order : let read : LinkedUnit := (i, .decl kind x e, env)
             let marker : LinkedUnit := (j, .decl .const y rhs, scope)
             us = [read, marker] ∨ us = [marker, read]) :
    Nonempty (MachineIntrinsicBudget.Capture ps s i env x e kind) := by
  obtain ⟨a, b, rows, first, _⟩ := seen.rows
  dsimp only at order
  rw [rows] at order
  rcases order with h | h <;> cases h <;> rcases first with f | f <;> cases f
  all_goals first | exact ⟨by assumption⟩ | simp_all

/-- The startup comparison maps the saved result, so it cannot recover
an observed member removed by a write to this receiver. -/
theorem compare_after_member_write (ps : List HostPromise) {written : List HostRef}
    {binding owner key : String} {w : World} (hw : HostPromise.Worlds ps w)
    (receiver : w.StableRead (.binding binding) (.identity owner))
    (observed : observedHostProperty owner key = true) (hit : HostRef.property owner key ∈ written)
    (s : State World.probe) {us : List LinkedUnit} (vs : List LinkedUnit)
    {i j : Nat} {env scope : Env} {x y : Name} {n : Float}
    (order : let read : LinkedUnit := (i, .decl .var x (.get (.prim (.globalRef binding) []) (.str key)), env)
             let marker : LinkedUnit := (j, .decl .const y (.num n), scope)
             us = [read, marker] ∨ us = [marker, read]) :
    compare? (HostPromise.withoutReads written ps).1 s us vs = none := by
  unfold compare?
  cases compared? (HostPromise.withoutReads written ps).1 s us vs with
  | none => rfl
  | some result =>
    obtain ⟨capture⟩ := result.down.capture (e := .get (.prim (.globalRef binding) []) (.str key)) rfl order
    exact (MachineIntrinsicBudget.noCapture_after_member_write ps hw receiver observed hit capture).elim

end EsmSplit.Approaches.Operations.MachineCapture

end
