module

public import EsmSplit.CoreJS.Footprint.HeapAccess
public import EsmSplit.CoreJS.Footprint.RegionFrame

@[expose] public section

/-! Region reachability and preservation for opaque requests. -/

namespace CoreJS

variable {W : World}

def objectTargets (targets : Std.HashSet Nat) (o : Obj) : Std.HashSet Nat := Id.run do
  let mut targets := targets
  if let some proto := o.proto then
    targets := targets.insert proto.region
  for (_, p) in o.props do
    for node in p.nodes do
      targets := targets.insert node.addr.region
  if let some code := o.code then
    match code with
    | .opaque _ _ cells _ =>
      for cell in cells do
        if let some addr := cell then
          targets := targets.insert addr.region
    | code =>
      for node in code.nodes do
        targets := targets.insert node.addr.region
  for node in o.internalNodes do
    targets := targets.insert node.addr.region
  return targets

/-- The capture list of an opaque function. -/
def Obj.opaqueCells? (o : Obj) : Option (List (Option Addr)) :=
  match o.code with
  | some (.opaque _ _ cells _) => some cells
  | _ => none

/-- Whether `cells` is the list `last` (a pointer comparison when it is). -/
def sameCells (cells : List (Option Addr)) : Option (List (Option Addr)) → Bool
  | some last => withPtrEq cells last (fun _ => cells == last) (fun h => by simp [h])
  | none => false

/-- `objectTargets` over a row. An opaque statement hands its functions one
capture list, often every binding of its module, so a list equal to the
previous function's adds no target and is skipped. -/
def rowTargets (row : Array Obj) : Std.HashSet Nat := Id.run do
  let mut targets : Std.HashSet Nat := {}
  let mut last : Option (List (Option Addr)) := none
  for o in row do
    match o.opaqueCells? with
    | some cells =>
      targets := objectTargets targets (if sameCells cells last then { o with code := none } else o)
      last := some cells
    | none => targets := objectTargets targets o
  return targets

/-- The envelope excludes the changed region and every binding an allocation initializer reads. -/
structure Away (r : Nat) (R : Addr → Prop) (A : HeapNode → Prop) : Prop where
  region : ∀ node, A node → node.addr.region ≠ r
  reads : ∀ a, A (.cell a) → ¬R a

/-- Replacing an unreachable region does not introduce new reachable nodes. -/
theorem Access.put {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W} {r : Nat}
    {R : Addr → Prop} (h : Access cells A s) (away : Away r R A) (H : Array Obj)
    (C : Array Binding) : Access cells A (s.put r H C) := by
  refine ⟨h.handed, h.supplied, fun a b ha he => h.closed a b ha ?_⟩
  cases he with
  | obj ho hn =>
    have hr := away.region _ ha
    simp only [HeapNode.addr] at hr
    rw [State.objAt_put, ite_eq_right hr] at ho
    exact .obj ho hn
  | cell hc hn =>
    have hr := away.region _ ha
    simp only [HeapNode.addr] at hr
    rw [State.cellAt_put, ite_eq_right hr] at hc
    exact .cell hc hn

theorem State.assign_writable (s : State W) (a : Addr) (v : Val) (c : Addr)
    (h : Writable s c) : Writable (s.assign a v) c := by
  obtain ⟨old, found⟩ := h
  by_cases same : c = a
  · subst c
    exact ⟨v, by simp [State.cellAt_assign_self, found]⟩
  · exact ⟨old, (State.cellAt_assign_other _ _ _ _ same).trans found⟩

/-- The store update frames every other region and each separately protected read binding. -/
theorem State.assign_preserves {r : Nat} {R : Addr → Prop} {A : HeapNode → Prop} (away : Away r R A)
    {a : Addr} (ha : A (.cell a)) (s : State W) (v : Val) : Preserves r R s (s.assign a v) := by
  have har : a.region ≠ r := away.region _ ha
  refine ⟨rfl, ?_, fun c hc => ?_, rfl, ?_, fun _ _ _ => rfl, fun _ _ _ _ h => h,
    State.assign_writable s a v, ⟨rfl, by simp [State.assign]⟩, List.prefix_refl _, List.prefix_refl _,
    ⟨fun q _ => ⟨rfl, ?_⟩, ?_⟩⟩
  · simp [State.assign, Array.getElem?_modify, har]
  · apply State.cellAt_assign_other
    intro hca
    exact away.reads a ha (hca ▸ hc)
  · intro c hc
    by_cases eq : c = a
    · subst c; simpa [State.cellAt_assign_self] using hc
    · simpa [State.cellAt_assign_other _ _ _ _ eq] using hc
  · simp only [State.assign, Array.getElem?_modify]
    split <;> cases s.cells[q]? <;> simp
  · intro c b found
    by_cases eq : c = a
    · subst c; exact ⟨some v, by simp [State.cellAt_assign_self, found]⟩
    · exact ⟨b.value, by simpa [State.cellAt_assign_other _ _ _ _ eq] using found⟩

end CoreJS

end
