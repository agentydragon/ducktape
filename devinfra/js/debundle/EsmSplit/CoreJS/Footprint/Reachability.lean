module

public import EsmSplit.CoreJS.Footprint.HeapAccess
public import EsmSplit.CoreJS.Footprint.RegionFrame

@[expose] public section

/-! Region reachability and preservation for opaque requests. -/

namespace CoreJS

variable {W : World}

/-- Incoming regions of the linked heap. Collapsing records to regions may add paths.
It cannot lose an actual heap edge. -/
structure IncomingRegions (s : State W) where
  incoming : Std.HashMap Nat (Std.HashSet Nat)
  complete : ∀ {src dst}, Edge s src dst →
    src.addr.region ∈ incoming.getD dst.addr.region {}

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

def addRegions (rows : Array (Array α)) (collect : Std.HashSet Nat → α → Std.HashSet Nat)
    (incoming : Std.HashMap Nat (Std.HashSet Nat)) : Std.HashMap Nat (Std.HashSet Nat) := Id.run do
  let mut incoming := incoming
  for (row, src) in rows.zipIdx do
    let mut targets : Std.HashSet Nat := {}
    for item in row do
      targets := collect targets item
    for dst in targets do
      incoming := incoming.insert dst ((incoming.getD dst {}).insert src)
  return incoming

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

/-- Each object's `allNodes p`, testing a capture list only when it is not the
previous opaque function's (`rowTargets`). -/
def rowAllNodes (p : HeapNode → Bool) :
    List Obj → Option (List (Option Addr)) → Bool
  | [], _ => true
  | o :: os, last =>
    match o.opaqueCells? with
    | some cells =>
      ({ o with code := none }.allNodes p && (sameCells cells last || o.allNodes p)) &&
        rowAllNodes p os (some cells)
    | none => o.allNodes p && rowAllNodes p os last

private theorem Obj.allNodes_split (o : Obj) (p : HeapNode → Bool) :
    o.allNodes p = ({ o with code := none }.allNodes p && o.code.toList.all (·.allNodes p)) := by
  simp [Obj.allNodes, Bool.and_assoc, Bool.and_comm, Bool.and_left_comm]

private theorem Obj.code_allNodes {o : Obj} {p : HeapNode → Bool} {cells : List (Option Addr)}
    (hc : o.opaqueCells? = some cells) :
    o.code.toList.all (·.allNodes p) = cells.all fun cell => cell.all fun a => p (.cell a) := by
  unfold Obj.opaqueCells? at hc
  split at hc
  · rename_i hcode
    cases hc
    simp [hcode, Code.allNodes]
  · cases hc

private theorem Obj.allNodes_of_cells {o : Obj} {p : HeapNode → Bool} {cells : List (Option Addr)}
    (hc : o.opaqueCells? = some cells) (rest : { o with code := none }.allNodes p = true)
    (tested : (cells.all fun cell => cell.all fun a => p (.cell a)) = true) :
    o.allNodes p = true := by
  rw [Obj.allNodes_split, Obj.code_allNodes hc, rest, tested]
  rfl

private theorem Obj.cells_of_allNodes {o : Obj} {p : HeapNode → Bool} {cells : List (Option Addr)}
    (hc : o.opaqueCells? = some cells) (ok : o.allNodes p = true) :
    (cells.all fun cell => cell.all fun a => p (.cell a)) = true := by
  rw [Obj.allNodes_split, Obj.code_allNodes hc, Bool.and_eq_true] at ok
  exact ok.2

private theorem rowAllNodes_sound {p : HeapNode → Bool} :
    ∀ {os : List Obj} {last : Option (List (Option Addr))},
      (∀ l, last = some l → (l.all fun cell => cell.all fun a => p (.cell a)) = true) →
      rowAllNodes p os last = true → ∀ o ∈ os, o.allNodes p = true
  | [], _, _, _, o, h => by cases h
  | o :: os, last, known, ok, x, hx => by
    unfold rowAllNodes at ok
    split at ok
    · rename_i cells hc
      simp only [Bool.and_eq_true, Bool.or_eq_true] at ok
      obtain ⟨⟨rest, tested⟩, tail⟩ := ok
      have cellsOk : (cells.all fun cell => cell.all fun a => p (.cell a)) = true := by
        rcases tested with same | whole
        · cases last with
          | none => simp [sameCells] at same
          | some l =>
            simp only [sameCells, withPtrEq, beq_iff_eq] at same
            subst same
            exact known _ rfl
        · exact Obj.cells_of_allNodes hc whole
      rcases List.mem_cons.mp hx with rfl | hx
      · exact Obj.allNodes_of_cells hc rest cellsOk
      · exact rowAllNodes_sound (fun l hl => by cases hl; exact cellsOk) tail x hx
    · simp only [Bool.and_eq_true] at ok
      rcases List.mem_cons.mp hx with rfl | hx
      · exact ok.1
      · exact rowAllNodes_sound known ok.2 x hx

def IncomingRegions.prepare? (s : State W) : Option (IncomingRegions s) := do
  let collectBinding := fun targets (b : Binding) =>
    b.nodes.foldl (fun targets node => targets.insert node.addr.region) targets
  let incoming := addRegions s.cells collectBinding
    (s.heap.zipIdx.foldl (init := {}) fun incoming (row, src) =>
      (rowTargets row).fold (init := incoming) fun incoming dst =>
        incoming.insert dst ((incoming.getD dst {}).insert src))
  let valid (src : Addr) (dst : HeapNode) :=
    (incoming.getD dst.addr.region {}).contains src.region
  if objects :
      s.heap.zipIdx.all (fun (row, q) => rowAllNodes (valid ⟨q, 0⟩) row.toList none) = true then
    if bindings : rowsCheck s.cells (fun a b => b.nodes.all (valid a)) = true then
      return ⟨incoming, by
        intro src dst edge
        cases edge with
        | @obj a o dst found mem =>
          have ok : o.allNodes (valid ⟨a.region, 0⟩) = true := by
            obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
            have rowOk := Array.all_eq_true_iff_forall_mem.mp objects (row, a.region)
              (Array.mem_zipIdx_iff_getElem?.2 hr)
            exact rowAllNodes_sound (fun _ h => by cases h) rowOk o
              (Array.mem_toList_iff.mpr (Array.mem_of_getElem? hi))
          rw [Obj.allNodes_eq] at ok
          exact List.all_eq_true.mp ok dst mem
        | cell found mem =>
          exact List.all_eq_true.mp (rowsCheck_entry bindings found) _ mem⟩
  none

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
