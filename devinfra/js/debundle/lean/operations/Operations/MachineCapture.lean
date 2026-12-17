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

/-- Both initializers are closed in every admitted world. Only assignment
to a hoisted var needs the original contents of its own destination. -/
inductive First (ps : List HostPromise) (s : State World.probe) : LinkedUnit → LinkedUnit → Prop where
  | read {i j : Nat} {env scope : Env} {x y : Name} {kind peerKind : DeclKind} {e rhs : Expr}
      (capture : MachineIntrinsicBudget.Capture ps s env x e kind)
      (peer : MachineIntrinsicBudget.Capture ps s scope y rhs peerKind)
      (apart : capture.dest ≠ peer.dest) :
      First ps s (i, .decl kind x e, env) (j, .decl peerKind y rhs, scope)

private def frame {ps s env x e kind} (id : Nat)
    (c : MachineIntrinsicBudget.Capture ps s env x e kind)
    {w : World} (hw : HostPromise.Worlds ps w) (d : Display) :
    MachineExchange.Framed (id, .decl kind x e, env) (linkState w d s) :=
  MachineExchange.Framed.declaration
    ⟨[], c.source.value, c.source.cost, fun t _ _ =>
      c.source.read w (HostPromise.intrinsics_worlds hw) t env⟩
    c.bound c.access.live (fun a h => (c.primitive a h).elim)

theorem First.machine {ps s a b} (seen : First ps s a b) :
    ∀ w, HostPromise.Worlds ps w → ∀ d fuel,
      Machine.runUnits fuel [a,b] (linkState w d s) = Machine.runUnits fuel [b,a] (linkState w d s) := by
  cases seen with
  | @read i j env scope x y kind peerKind e rhs capture peer apart =>
    apply MachineExchange.commuteFramedFor
    intro w hw d
    refine ⟨frame i capture hw d, frame j peer hw d, apart, ?_, ?_⟩
    · change peer.dest ∉ (if kind == .var then [capture.dest] else [])
      split <;> simp [Ne.symm apart]
    · change capture.dest ∉ (if peerKind == .var then [peer.dest] else [])
      split <;> simp [apart]

def first? (ps : List HostPromise) (s : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (First ps s a b))
  | (_, .decl kind x e, env), (_, .decl peerKind y rhs, scope) => do
    let capture ← MachineIntrinsicBudget.capture? ps s env x e kind
    let peer ← MachineIntrinsicBudget.capture? ps s scope y rhs peerKind
    -- Keep unconditional exchanges on the ordinary machine path.
    guard (capture.source.usesHost || peer.source.usesHost)
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ peer.dest)) | none
    return ⟨.read capture peer apart⟩
  | _, _ => none

structure Comparison (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b, us = [a,b] ∧ First ps s a b ∧ SameUnits [b,a] vs
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

def compared? (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Option (PLift (Comparison ps s us vs))
  | [a,b], vs => do
    let ⟨seen⟩ ← first? ps s a b
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] vs).toOption
    return ⟨⟨⟨a, b, rfl, seen, ordered.same⟩, fun w hw d n =>
      (seen.machine w hw d (n+2)).trans (congrFun (ordered.runs w n) _)⟩⟩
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

/-- Both orders retain the checked destination and source for each row. -/
theorem Comparison.capture {ps : List HostPromise} {s : State World.probe}
    {us vs : List LinkedUnit} {i j : Nat} {env scope : Env} {x y : Name} {kind : DeclKind}
    {e rhs : Expr} {peerKind : DeclKind} (seen : Comparison ps s us vs)
    (order : let read : LinkedUnit := (i, .decl kind x e, env)
             let marker : LinkedUnit := (j, .decl peerKind y rhs, scope)
             us = [read, marker] ∨ us = [marker, read]) :
    Nonempty (MachineIntrinsicBudget.Capture ps s env x e kind) := by
  obtain ⟨a, b, rows, first, _⟩ := seen.rows
  dsimp only at order
  rw [rows] at order
  rcases order with h | h <;> cases h <;> cases first <;> exact ⟨by assumption⟩

/-- The startup comparison maps the saved result, so it cannot recover
an observed member removed by a write to this receiver. -/
theorem compare_after_member_write (ps : List HostPromise) {written : List HostRef}
    {binding owner key : String} {w : World} (hw : HostPromise.Worlds ps w)
    (receiver : w.StableRead (.binding binding) (.identity owner))
    (observed : observedHostProperty owner key = true) (hit : HostRef.property owner key ∈ written)
    (s : State World.probe) {us : List LinkedUnit} (vs : List LinkedUnit)
    {i j : Nat} {env scope : Env} {x y : Name} {kind peerKind : DeclKind} {rhs : Expr}
    (order : let read : LinkedUnit := (i, .decl kind x (.get (.prim (.globalRef binding) []) (.str key)), env)
             let marker : LinkedUnit := (j, .decl peerKind y rhs, scope)
             us = [read, marker] ∨ us = [marker, read]) :
    compare? (HostPromise.withoutReads written ps).1 s us vs = none := by
  unfold compare?
  cases compared? (HostPromise.withoutReads written ps).1 s us vs with
  | none => rfl
  | some result =>
    obtain ⟨capture⟩ := result.down.capture (e := .get (.prim (.globalRef binding) []) (.str key)) order
    exact (MachineIntrinsicBudget.noCapture_after_member_write ps hw receiver observed hit capture).elim

end EsmSplit.Approaches.Operations.MachineCapture

end
