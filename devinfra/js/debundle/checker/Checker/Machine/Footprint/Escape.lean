module

public import Checker.Machine.Footprint.Edit
public import EsmSplit.CoreJS.Footprint.HeapAccess
public import Std.Data.HashSet

public section

/-! Which regions escaped to the host or to an unknown statement.

The escaped regions enclose a state if every reference from inside them stays
inside. Their content may be unknown. A local region is known, so its
references can be read off the probe state, and it can join the set. -/

namespace Debundle.Checker.Footprint

open CoreJS

abbrev Regions := Std.HashSet Nat

@[expose] def Regions.Inside (escaped : Regions) (node : HeapNode) : Prop := node.addr.region ∈ escaped

/-- The set encloses the state and holds every object given to the host. -/
abbrev Encloses (escaped : Regions) {w : World} (t : State w) : Prop := Access [] escaped.Inside t

/-- The content of a heap node. -/
@[expose] def Point.of : HeapNode → Point
  | .obj a => .object a
  | .cell a => .binding a

/-! ## References that a symbol adds -/

private def Val.symbol? : Val → Option String
  | .host name => if (symbolOf? name).isSome then some name else none
  | _ => none

private def fieldSymbol? (e : PropertyKey × Property) : Option String :=
  match e.2 with
  | .data v _ _ _ => Val.symbol? v
  | _ => none

private theorem val_nodes {σ : Valuation} {v : Val} {node : HeapNode} (mem : node ∈ (Fill.fill σ v).nodes) :
    node ∈ v.nodes ∨ ∃ name, Val.symbol? v = some name ∧ node ∈ (σ name).nodes := by
  cases v with
  | host name =>
    change node ∈ (if (symbolOf? name).isSome then σ name else .host name).nodes at mem
    split at mem
    · rename_i named; exact .inr ⟨name, by simp [Val.symbol?, named], mem⟩
    · exact .inl mem
  | _ => exact .inl mem

private theorem binding_nodes {σ : Valuation} {b : Binding} {node : HeapNode} (mem : node ∈ (Fill.fill σ b).nodes) :
    node ∈ b.nodes ∨ ∃ name, b.value.bind Val.symbol? = some name ∧ node ∈ (σ name).nodes := by
  obtain ⟨value, _⟩ := b
  cases value with
  | none => exact .inl mem
  | some v => simpa [Binding.nodes] using val_nodes (σ := σ) (v := v) (by simpa [Binding.nodes, Fill.fill] using mem)

private theorem object_nodes {σ : Valuation} {o : Obj} {node : HeapNode} (mem : node ∈ (Fill.fill σ o).nodes) :
    node ∈ o.nodes ∨ ∃ name ∈ o.props.filterMap fieldSymbol?, node ∈ (σ name).nodes := by
  change node ∈ o.proto.toList.map HeapNode.obj ++ (o.props.map (Fill.fill σ)).flatMap (fun p => p.2.nodes) ++
    o.code.toList.flatMap Code.nodes ++ o.internalNodes at mem
  simp only [Obj.nodes, List.mem_append] at mem ⊢
  rcases mem with ((proto | field) | code) | inner
  · exact .inl (.inl (.inl (.inl proto)))
  · obtain ⟨e, there, mem⟩ := List.mem_flatMap.mp field
    obtain ⟨⟨k, p⟩, here, rfl⟩ := List.mem_map.mp there
    cases p with
    | data v _ _ _ =>
      rcases val_nodes (σ := σ) (v := v) mem with plain | ⟨name, named, mem⟩
      · exact .inl (.inl (.inl (.inr (List.mem_flatMap.mpr ⟨_, here, plain⟩))))
      · exact .inr ⟨name, List.mem_filterMap.mpr ⟨_, here, named⟩, mem⟩
    | _ => exact .inl (.inl (.inl (.inr (List.mem_flatMap.mpr ⟨_, here, mem⟩))))
  · exact .inl (.inl (.inr code))
  · exact .inl (.inr inner)

/-- What a node refers to depends only on its content. -/
theorem edge_of_view {w w' : World} {t : State w} {t' : State w'} {src dst : HeapNode}
    (same : (Point.of src).view t = (Point.of src).view t') (edge : Edge t src dst) : Edge t' src dst := by
  cases edge with
  | cell found mem => exact .cell ((View.binding.inj same).symm.trans found) mem
  | obj found mem => exact .obj ((View.object.inj same).symm.trans found) mem

/-! ## Growing the set -/

/-- The content at `p` is known and refers only into the set. A symbol must
stand for a value that does so too. -/
private def pointInside (s : State World.probe) (known : Point → Bool) (symbols : Std.HashSet String) (escaped : Regions)
    (p : Point) : Bool :=
  known p && match p.view s with
  | .binding (some b) => b.nodes.all (fun n => escaped.contains n.addr.region) && (b.value.bind Val.symbol?).all symbols.contains
  | .object (some o) =>
    o.allNodes (fun n => escaped.contains n.addr.region) && (o.props.filterMap fieldSymbol?).all symbols.contains
  | _ => true

/-- The whole content of the region is known and refers only into the set. -/
private def regionInside (s : State World.probe) (known : Point → Bool) (symbols : Std.HashSet String) (escaped : Regions)
    (r : Nat) : Bool :=
  known (.bindingCount r) && known (.objectCount r) &&
    (List.range (((s.cells[r]?).map Array.size).getD 0)).all (pointInside s known symbols escaped <| .binding ⟨r, ·⟩) &&
    (List.range (((s.heap[r]?).map Array.size).getD 0)).all (pointInside s known symbols escaped <| .object ⟨r, ·⟩)

/-- Whether `added` may join the set after the points in `written` changed. -/
def joins (s : State World.probe) (known : Point → Bool) (symbols : Std.HashSet String) (escaped : Regions) (added : List Nat)
    (written : List Point) : Bool :=
  let all := escaped.insertMany added
  added.all (regionInside s known symbols all) && written.all fun
    | .binding a => !escaped.contains a.region || pointInside s known symbols all (.binding a)
    | .object a => !escaped.contains a.region || pointInside s known symbols all (.object a)
    | _ => true

variable {w : World} {s : State World.probe} {t : State w} {σ : Valuation} {known : Point → Bool} {symbols : Std.HashSet String}

private theorem pointInside_edge {escaped : Regions} {src dst : HeapNode} {p : Point}
    (ok : pointInside s known symbols escaped p = true) (view : ∀ p, known p = true → p.view t = (p.view s).fill σ)
    (values : ∀ name ∈ symbols, ∀ node ∈ (σ name).nodes, escaped.Inside node)
    (here : p = .of src) (edge : Edge t src dst) : escaped.Inside dst := by
  simp only [pointInside, Bool.and_eq_true] at ok
  have same := view p ok.1
  cases edge with
  | @cell a b _ found mem =>
    subst here
    simp only [Point.of, Point.view, View.fill, found, View.binding.injEq] at same ok
    obtain ⟨b₀, there, rfl⟩ := Option.map_eq_some_iff.mp same.symm
    simp only [there, Bool.and_eq_true] at ok
    rcases binding_nodes mem with plain | ⟨name, named, mem⟩
    · exact Std.HashSet.mem_iff_contains.mpr (List.all_eq_true.mp ok.2.1 _ plain)
    · exact values name (Std.HashSet.mem_iff_contains.mpr (by simpa [named] using ok.2.2)) _ mem
  | @obj a o _ found mem =>
    subst here
    simp only [Point.of, Point.view, View.fill, found, View.object.injEq] at same ok
    obtain ⟨o₀, there, rfl⟩ := Option.map_eq_some_iff.mp same.symm
    simp only [there, Bool.and_eq_true, Obj.allNodes_eq] at ok
    rcases object_nodes mem with plain | ⟨name, named, mem⟩
    · exact Std.HashSet.mem_iff_contains.mpr (List.all_eq_true.mp ok.2.1 _ plain)
    · exact values name (Std.HashSet.mem_iff_contains.mpr (List.all_eq_true.mp ok.2.2 _ named)) _ mem

private theorem index_lt {α : Type} {rows : Array (Array α)} {a : Addr} {x : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some x) {n : Option Nat} (size : (rows[a.region]?).map Array.size = n) :
    a.index < n.getD 0 := by
  obtain ⟨row, here, at_⟩ := Option.bind_eq_some_iff.mp found
  subst size
  simpa [here] using (Array.getElem?_eq_some_iff.mp at_).1

/-- Regions with known content join a set that encloses the state. `before`
holds for every reference that the last statement did not write. -/
theorem Encloses.join {escaped : Regions} {added : List Nat} {written : List Point}
    (ok : joins s known symbols escaped added written = true)
    (view : ∀ p, known p = true → p.view t = (p.view s).fill σ)
    (values : ∀ name ∈ symbols, ∀ node ∈ (σ name).nodes, escaped.Inside node)
    (handed : ∀ a ∈ t.world.handed, escaped.Inside (.obj a))
    (before : ∀ src dst, escaped.Inside src → Point.of src ∉ written →
      Edge t src dst → escaped.Inside dst) :
    Encloses (escaped.insertMany added) t := by
  have wider {node : HeapNode} (h : escaped.Inside node) : Regions.Inside (escaped.insertMany added) node :=
    Std.HashSet.mem_insertMany_list.mpr (.inl h)
  have values' : ∀ name ∈ symbols, ∀ node ∈ (σ name).nodes, Regions.Inside (escaped.insertMany added) node :=
    fun name mem node there => wider (values name mem node there)
  simp only [joins, Bool.and_eq_true, List.all_eq_true] at ok
  refine ⟨fun a mem => wider (handed a mem), by simp, fun src dst inside edge => ?_⟩
  by_cases old : escaped.Inside src
  · by_cases wrote : Point.of src ∈ written
    · have checked := ok.2 _ wrote
      cases src with
      | obj a | cell a =>
        have there : escaped.contains a.region = true := old
        simp only [Point.of, there, Bool.not_true, Bool.false_or] at checked
        exact pointInside_edge checked view values' rfl edge
    · exact wider (before src dst old wrote edge)
  · have new : src.addr.region ∈ added := by
      rcases Std.HashSet.mem_insertMany_list.mp inside with h | h
      · exact absurd h old
      · simpa using h
    have row := ok.1 _ new
    simp only [regionInside, Bool.and_eq_true, List.all_eq_true, List.mem_range] at row
    cases src with
    | cell a =>
      obtain ⟨_, mem⟩ := id edge
      have size := view _ row.1.1.1
      simp only [Point.view, View.fill, View.count.injEq] at size
      refine pointInside_edge (row.1.2 a.index ?_) view values' rfl edge
      cases edge with
      | cell found _ => exact index_lt found size
    | obj a =>
      have size := view _ row.1.1.2
      simp only [Point.view, View.fill, View.count.injEq] at size
      refine pointInside_edge (row.2 a.index ?_) view values' rfl edge
      cases edge with
      | obj found _ => exact index_lt found size

/-- The set never holds every region. -/
theorem Regions.exists_outside (escaped : Regions) : ∃ r, r ∉ escaped :=
  ⟨escaped.toList.max?.getD 0 + 1, fun mem =>
    absurd (List.le_max?_getD_of_mem (k := 0) (Std.HashSet.mem_toList.mpr mem)) (by omega)⟩

/-! ## Finding the regions that join -/

/-- The regions outside the set that `roots` and the written points lead to.
`joins` checks the result, so nothing is proved about this search. -/
def reach (s : State World.probe) (escaped : Regions) (roots : List Nat) (written : List Point) : List Nat := Id.run do
  let mut seen := escaped
  let mut found := []
  let mut todo := roots.toArray
  for p in written do
    match p with
    | .binding a => if escaped.contains a.region then
        for b in s.cellAt a do todo := b.nodes.foldl (fun todo n => todo.push n.addr.region) todo
    | .object a => if escaped.contains a.region then
        for o in s.objAt a do todo := o.nodes.foldl (fun todo n => todo.push n.addr.region) todo
    | _ => pure ()
  repeat
    let some r := todo.back? | break
    todo := todo.pop
    unless seen.contains r do
      seen := seen.insert r
      found := r :: found
      for b in s.cells[r]?.getD #[] do todo := b.nodes.foldl (fun todo n => todo.push n.addr.region) todo
      for o in s.heap[r]?.getD #[] do todo := o.nodes.foldl (fun todo n => todo.push n.addr.region) todo
  return found

end Debundle.Checker.Footprint
end
