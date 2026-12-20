module

public import Operations.LinkedExchange
public import Operations.Machine.Exchange
public import Operations.Machine.IntrinsicBudget
public import Operations.Machine.Schedule

public section

namespace EsmSplit.Approaches.Operations.MachineCapture

open CoreJS CoreJS.LinkedBehavior

/-- Compare linked addresses, including aliases, at the reached store. -/
inductive First (ps : List HostPromise) (s : State World.probe) : LinkedUnit → LinkedUnit → Prop where
  | read {i j : Nat} {env scope : Env} {x y : Name} {kind peerKind : DeclKind} {e rhs : Expr}
      (capture : MachineIntrinsicBudget.Capture ps s env x e kind)
      (peer : MachineIntrinsicBudget.Capture ps s scope y rhs peerKind)
      (apart : capture.dest ≠ peer.dest)
      (left : peer.dest ∉ capture.source.cells) (right : capture.dest ∉ peer.source.cells) :
      First ps s (i, .decl kind x e, env) (j, .decl peerKind y rhs, scope)

@[expose] def frame {ps s env x e kind} (id : Nat)
    (c : MachineIntrinsicBudget.Capture ps s env x e kind)
    {w : World} (hw : HostPromise.Worlds ps w) (d : Display) :
    MachineExchange.Framed (id, .decl kind x e, env) (linkState w d s) :=
  MachineExchange.Framed.declaration
    ⟨c.source.cells, c.source.value, c.source.cost, fun _ same _ =>
      c.source.derivation.read (HostPromise.intrinsics_worlds hw) same⟩
    c.bound c.access.live (fun a h => (c.primitive a h).elim)

theorem First.machine {ps s a b} (seen : First ps s a b) :
    ∀ w, HostPromise.Worlds ps w → ∀ d fuel,
      Machine.runUnits fuel [a,b] (linkState w d s) = Machine.runUnits fuel [b,a] (linkState w d s) := by
  cases seen with
  | @read i j env scope x y kind peerKind e rhs capture peer apart left right =>
    apply MachineExchange.commuteFramedFor
    intro w hw d
    refine ⟨frame i capture hw d, frame j peer hw d, apart, ?_, ?_⟩
    · change peer.dest ∉ (if kind == .var then capture.dest :: capture.source.cells else capture.source.cells)
      split <;> simp [Ne.symm apart, left]
    · change capture.dest ∉ (if peerKind == .var then peer.dest :: peer.source.cells else peer.source.cells)
      split <;> simp [apart, right]

def first? (ps : List HostPromise) (s : State World.probe) (priorHost : Bool) :
    (a b : LinkedUnit) → Option (PLift (First ps s a b))
  | (_, .decl kind x e, env), (_, .decl peerKind y rhs, scope) => do
    let capture ← MachineIntrinsicBudget.capture? ps s env x e kind
    let peer ← MachineIntrinsicBudget.capture? ps s scope y rhs peerKind
    -- Keep unconditional exchanges on the ordinary machine path.
    guard (priorHost || capture.source.usesHost || peer.source.usesHost)
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ peer.dest)) | none
    let .isTrue left := (inferInstance : Decidable (peer.dest ∉ capture.source.cells)) | none
    let .isTrue right := (inferInstance : Decidable (capture.dest ∉ peer.source.cells)) | none
    return ⟨.read capture peer apart left right⟩
  | _, _ => none

structure Comparison (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b, us = [a,b] ∧ First ps s a b ∧ SameUnits [b,a] vs
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

def compared? (ps : List HostPromise) (s : State World.probe) (priorHost : Bool) :
    (us vs : List LinkedUnit) → Option (PLift (Comparison ps s us vs))
  | [a,b], vs => do
    let ⟨seen⟩ ← first? ps s priorHost a b
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] vs).toOption
    return ⟨⟨⟨a, b, rfl, seen, ordered.same⟩, fun w hw d n =>
      (seen.machine w hw d (n+2)).trans (congrFun (ordered.runs w n) _)⟩⟩
  | _, _ => none

/-- Check the tail in the store reached by the common declarations.
Each initializer can itself exhaust the available fuel. -/
inductive Walk (ps : List HostPromise) (us vs : List LinkedUnit) :
    State World.probe → List LinkedUnit → Prop where
  | swap {s} (tail : Comparison ps s us vs) : Walk ps us vs s []
  | step {s env x e kind i pre} (row : MachineIntrinsicBudget.Capture ps s env x e kind)
      (rest : Walk ps us vs {s.assign row.dest row.source.value with region := 0} pre) :
      Walk ps us vs s ((i, .decl kind x e, env) :: pre)

private def walk? (ps : List HostPromise) (us vs : List LinkedUnit) (s : State World.probe) (priorHost : Bool) :
    (pre : List LinkedUnit) → Option (PLift (Walk ps us vs s pre))
  | [] => do
    let ⟨tail⟩ ← compared? ps s priorHost us vs
    return ⟨.swap tail⟩
  | (_, .decl kind x e, env) :: pre => do
    let row ← MachineIntrinsicBudget.capture? ps s env x e kind
    let ⟨rest⟩ ← walk? ps us vs {s.assign row.dest row.source.value with region := 0}
      (priorHost || row.source.usesHost) pre
    return ⟨.step row rest⟩
  | _ => none

inductive Prefixed (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | intro {pre other us vs : List LinkedUnit}
      (ordered : MachineExchange.Ordered pre other) (walk : Walk ps us vs s pre) :
      Prefixed ps s (pre ++ us) (other ++ vs)

theorem Walk.machine {ps us vs s pre} (walk : Walk ps us vs s pre) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) (pre ++ us) (linkState w d s) =
        Machine.runUnits (n+2) (pre ++ vs) (linkState w d s) := by
  intro w hw d n
  induction walk with
  | swap tail => exact tail.machine w hw d n
  | @step s env x e kind i pre row _ ih =>
    let head := frame i row hw d
    exact MachinePrefix.congrCons _ (head.step (n+2) _ (CellsAgree.refl _ _) rfl) ih

theorem Prefixed.machine {ps s us vs} (rows : Prefixed ps s us vs) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s) := by
  cases rows with
  | intro ordered walk =>
    intro w hw d n
    rw [walk.machine w hw d n, MachineExchange.append, MachineExchange.append, ← ordered.runs w n]

def prefixed? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (Prefixed ps s us vs)) := do
  let cut := us.length - 2
  guard (cut > 0)
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered (us.take cut) (vs.take cut)).toOption
  let ⟨walk⟩ ← walk? ps (us.drop cut) (vs.drop cut) s false (us.take cut)
  return ⟨by simpa only [List.take_append_drop] using Prefixed.intro ordered walk⟩

/-- Resolve the crossed declarations at the actual prefix state. -/
def crossing? (ps : List HostPromise) (s : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (Walk ps [a,b] [b,a] s pre)) := do
  guard (!ps.isEmpty)
  walk? ps [a,b] [b,a] s false pre

/-- A crossing retains the declarations that reach the pair, and leaves the
remaining units untouched. Both fuel exhaustion and success propagate to that tail. -/
inductive Crossing (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | swap {pre a b tail} (walk : Walk ps [a,b] [b,a] s pre) :
      Crossing ps s (pre ++ a :: b :: tail) (pre ++ b :: a :: tail)
  | linked {pre a b tail} (pair : MachineExchange.PairAt (fun w t => ∃ d, t = linkState w d s) pre a b) :
      Crossing ps s (pre ++ a :: b :: tail) (pre ++ b :: a :: tail)

theorem Crossing.machine {ps s us vs} (cross : Crossing ps s us vs) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s) := by
  cases cross with
  | @linked pre a b tail pair =>
    intro w _ d n
    apply MachineExchange.afterPrefix
    intro mid ran
    change Machine.runUnits _ ([a,b] ++ tail) mid = Machine.runUnits _ ([b,a] ++ tail) mid
    rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply,
      pair w n _ ⟨d,rfl⟩ mid ran]
  | @swap pre a b tail walk =>
    intro w hw d n
    have left : pre ++ a :: b :: tail = (pre ++ [a,b]) ++ tail := by simp
    have right : pre ++ b :: a :: tail = (pre ++ [b,a]) ++ tail := by simp
    rw [left, right]
    rw [MachineExchange.append (n+2) (pre ++ [a,b]) tail, MachineExchange.append (n+2) (pre ++ [b,a]) tail,
      M.bind_apply, M.bind_apply, walk.machine w hw d n]

inductive Script (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | done {us vs} (ordered : MachineExchange.Ordered us vs) : Script ps s us vs
  | step {us mid vs} (cross : Crossing ps s us mid) (rest : Script ps s mid vs) : Script ps s us vs

theorem Script.machine {ps s us vs} (script : Script ps s us vs) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s) := by
  intro w hw d n
  induction script with
  | done ordered => exact congrFun (ordered.runs w n) _
  | step cross _ ih => exact (cross.machine w hw d n).trans ih

def script? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit)
    (positions : List Nat) : Option (PLift (Script ps s us vs)) :=
  (MachineExchange.foldScript (R := Script ps s) (S := Crossing ps s) Script.done Script.step
    (fun pre a b _ =>
      ((crossing? ps s pre a b).map fun h => ⟨.swap h.down⟩) <|>
        ((LinkedExchange.step? s pre a b).map fun h => ⟨.linked h.down⟩))
    us vs positions).toOption

/-- Startup requires only the machine half of the comparison. -/
def compare? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s))) :=
  (compared? ps s false us vs).map fun h => ⟨h.down.machine⟩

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
  cases compared? (HostPromise.withoutReads written ps).1 s false us vs with
  | none => rfl
  | some result =>
    obtain ⟨capture⟩ := result.down.capture (e := .get (.prim (.globalRef binding) []) (.str key)) order
    exact (MachineIntrinsicBudget.noCapture_after_member_write ps hw receiver observed hit capture).elim

end EsmSplit.Approaches.Operations.MachineCapture

end
