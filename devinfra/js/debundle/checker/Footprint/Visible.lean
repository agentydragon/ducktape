module

public import Checker.Footprint.Probe
public import Checker.Statement.Unreached
public import CoreJS.Heap.Targets
public import Std.Data.HashSet.Lemmas
public import Std.Data.TreeSet.Lemmas

public section

/-! Which regions opaque code may have reached.

A set of regions is closed when no object or binding in it refers to a region
outside. An opaque statement then keeps every other region
(`MachineUnreached`), so the probe state still describes those. This module
grows such a set: a region joins when a statement names it, or when a
statement stores a reference to it in a region of the set. Its content is
known at that point, so only the regions that join need a check. -/

namespace Debundle.Checker.Footprint

open CoreJS MachineUnreached

variable {σ : Valuation} {p : HeapNode → Bool} {names : Std.HashSet String}

/-- A symbol in this value is one whose value was already reachable. -/
def named (names : Std.HashSet String) : Val → Bool
  | .host name => (symbolOf? name).isNone || names.contains name
  | _ => true

private theorem Val.fill_nodes (known : ∀ name ∈ names, ∀ n ∈ (σ name).nodes, p n = true) {v : Val}
    (ok : named names v = true) (nodes : v.nodes.all p = true) : (fill σ v).nodes.all p = true := by
  cases v with
  | host name =>
    change (fillVal σ (.host name)).nodes.all p = true
    simp only [fillVal]
    split
    · rename_i symbol
      simp only [named, Bool.or_eq_true, Option.isNone_iff_eq_none] at ok
      rcases ok with plain | mem
      · simp [plain] at symbol
      · exact List.all_eq_true.mpr (known name (Std.HashSet.mem_iff_contains.mpr mem))
    · exact nodes
  | _ => exact nodes

/-- The binding refers only to allowed nodes, whatever values its symbols have. -/
def bindingOk (names : Std.HashSet String) (p : HeapNode → Bool) (b : Binding) : Bool :=
  b.nodes.all p && b.value.all (named names)

private theorem bindingOk_fill (known : ∀ name ∈ names, ∀ n ∈ (σ name).nodes, p n = true) {b : Binding}
    (ok : bindingOk names p b = true) : ∀ n ∈ (fill σ b).nodes, p n = true := by
  obtain ⟨v, m⟩ := b
  cases v with
  | none => intro n mem; cases mem
  | some v =>
    simp only [bindingOk, Bool.and_eq_true, Binding.nodes, Option.toList_some, List.flatMap_cons, List.flatMap_nil,
      List.append_nil, Option.all_some] at ok
    intro n mem
    refine List.all_eq_true.mp (Val.fill_nodes known ok.2 ok.1) n ?_
    simpa [Binding.nodes, fill, Fill.fill] using mem

def objectOk (names : Std.HashSet String) (p : HeapNode → Bool) (o : Obj) : Bool :=
  o.allNodes p && o.props.all fun (_, q) => match q with
    | .data v _ _ _ => named names v
    | _ => true

private theorem objectOk_fill (known : ∀ name ∈ names, ∀ n ∈ (σ name).nodes, p n = true) {o : Obj}
    (ok : objectOk names p o = true) : ∀ n ∈ (fill σ o).nodes, p n = true := by
  rw [← List.all_eq_true, ← Obj.allNodes_eq]
  simp only [objectOk, Bool.and_eq_true] at ok
  obtain ⟨nodes, symbols⟩ := ok
  simp only [Obj.allNodes, Bool.and_eq_true] at nodes
  obtain ⟨⟨⟨⟨⟨⟨⟨⟨proto, old⟩, code⟩, set⟩, map⟩, promise⟩, cursor⟩, proxy⟩, generator⟩ := nodes
  have props : (o.props.map (fill σ)).all (fun prop => prop.2.nodes.all p) = true := by
    rw [List.all_map]
    refine List.all_eq_true.mpr fun ⟨k, q⟩ mem => ?_
    have ok := List.all_eq_true.mp symbols _ mem
    have old := List.all_eq_true.mp old _ mem
    cases q with
    | data v => exact Val.fill_nodes known ok old
    | _ => exact old
  change ({ o with props := o.props.map (fill σ) } : Obj).allNodes p = true
  simp only [Obj.allNodes, Bool.and_eq_true]
  exact ⟨⟨⟨⟨⟨⟨⟨⟨proto, props⟩, code⟩, set⟩, map⟩, promise⟩, cursor⟩, proxy⟩, generator⟩

@[expose] def within (visible : Std.TreeSet Nat) (n : HeapNode) : Bool := visible.contains n.addr.region

@[expose] def Closed {w : World} (visible : Std.TreeSet Nat) (s : State w) : Prop :=
  CoreJS.Closed (· ∈ visible) s

/-- The content of one point refers only to visible regions. -/
def pointOk (names : Std.HashSet String) (visible : Std.TreeSet Nat) (s : Probe) : Point → Bool
  | .binding a => (s.cellAt a).all (bindingOk names (within visible))
  | .object a => (s.objAt a).all (objectOk names (within visible))
  | _ => true

def regionOk (names : Std.HashSet String) (visible : Std.TreeSet Nat) (s : Probe) (r : Nat) : Bool :=
  ((s.bindings? r).getD #[]).all (bindingOk names (within visible)) &&
    ((s.objects? r).getD #[]).all (objectOk names (within visible))

private theorem regionOk_binding {visible : Std.TreeSet Nat} {s : Probe} {a : Addr}
    (ok : regionOk names visible s a.region = true) : pointOk names visible s (.binding a) = true := by
  simp only [pointOk, Probe.cellAt]
  cases found : (s.bindings? a.region).bind (·[a.index]?) with
  | none => rfl
  | some b =>
    obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
    simp only [regionOk, hr, Option.getD_some, Bool.and_eq_true] at ok
    exact Array.all_eq_true_iff_forall_mem.mp ok.1 b (Array.mem_of_getElem? hi)

private theorem regionOk_object {visible : Std.TreeSet Nat} {s : Probe} {a : Addr}
    (ok : regionOk names visible s a.region = true) : pointOk names visible s (.object a) = true := by
  simp only [pointOk, Probe.objAt]
  cases found : (s.objects? a.region).bind (·[a.index]?) with
  | none => rfl
  | some b =>
    obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
    simp only [regionOk, hr, Option.getD_some, Bool.and_eq_true] at ok
    exact Array.all_eq_true_iff_forall_mem.mp ok.2 b (Array.mem_of_getElem? hi)

/-- The region that a point describes. -/
@[expose] def Point.region? : Point → Option Nat
  | .binding a | .slot a | .object a => some a.region
  | .bindingCount r | .objectCount r => some r
  | .answer .. => none

/-- A closed set stays closed when the regions that join refer only to the new
set, and so does whatever was written into the old one. `s` describes `t` at
every point that `holds`; outside the old set that is every point. -/
theorem Closed.grow {w : World} {visible : Std.TreeSet Nat} {added : List Nat} {mid t : State w}
    {s : Probe} {holds : Point → Bool} {written : List Point} (old : Closed visible mid)
    (handed : t.world.handed = mid.world.handed) (same : ∀ q r, q.region? = some r → r ∈ visible → q ∉ written → q.view t = q.view mid)
    (agree : ∀ q, holds q = true → q.view t = (q.view s.state).fill σ)
    (exact : ∀ q r, q.region? = some r → r ∉ visible → holds q = true)
    (known : ∀ name ∈ names, ∀ n ∈ (σ name).nodes, n.addr.region ∈ visible)
    (rows : added.all (regionOk names (visible.insertMany added) s) = true)
    (stored : written.all (fun q => holds q && pointOk names (visible.insertMany added) s q) = true) :
    Closed (visible.insertMany added) t := by
  let next := visible.insertMany added
  have keep {r : Nat} (h : r ∈ visible) : r ∈ next := Std.TreeSet.mem_insertMany_list.mpr (.inl h)
  have named : ∀ name ∈ names, ∀ n ∈ (σ name).nodes, within next n = true := fun name mem n node =>
    Std.TreeSet.mem_iff_contains.mp (keep (known name mem n node))
  have joined {r : Nat} (mem : r ∈ next) (fresh : r ∉ visible) : regionOk names next s r = true := by
    rcases Std.TreeSet.mem_insertMany_list.mp mem with h | h
    · exact absurd h fresh
    · exact List.all_eq_true.mp rows r (List.contains_iff_mem.mp h)
  have write {q : Point} (mem : q ∈ written) : holds q = true ∧ pointOk names next s q = true := by
    simpa using List.all_eq_true.mp stored q mem
  refine ⟨fun a mem => keep (old.handed a (handed ▸ mem)), fun a reached o found dst node => ?_,
    fun a reached b found dst node => ?_⟩
  rotate_left
  · have found : t.cellAt a = some b := found
    have view (q : holds (.binding a) = true) (ok : pointOk names next s (.binding a) = true) :
        within next dst = true := by
      have at_a := agree _ q
      simp only [Point.view, View.fill, View.binding.injEq, found, s.state_cellAt] at at_a
      obtain ⟨c, here, eq⟩ := Option.map_eq_some_iff.mp at_a.symm
      simp only [pointOk, here, Option.all_some] at ok
      exact bindingOk_fill named ok dst (eq ▸ node)
    by_cases mem : Point.binding a ∈ written
    · exact Std.TreeSet.mem_iff_contains.mpr (view (write mem).1 (write mem).2)
    · by_cases inside : a.region ∈ visible
      · have before := same _ _ rfl inside mem
        simp only [Point.view, View.binding.injEq, found] at before
        exact keep (old.cells a inside b before.symm dst node)
      · exact Std.TreeSet.mem_iff_contains.mpr
          (view (exact _ _ rfl inside) (regionOk_binding (joined reached inside)))
  · have found : t.objAt a = some o := found
    have view (q : holds (.object a) = true) (ok : pointOk names next s (.object a) = true) :
        within next dst = true := by
      have at_a := agree _ q
      simp only [Point.view, View.fill, View.object.injEq, found, s.state_objAt] at at_a
      obtain ⟨c, here, eq⟩ := Option.map_eq_some_iff.mp at_a.symm
      simp only [pointOk, here, Option.all_some] at ok
      exact objectOk_fill named ok dst (eq ▸ node)
    by_cases mem : Point.object a ∈ written
    · exact Std.TreeSet.mem_iff_contains.mpr (view (write mem).1 (write mem).2)
    · by_cases inside : a.region ∈ visible
      · have before := same _ _ rfl inside mem
        simp only [Point.view, View.object.injEq, found] at before
        exact keep (old.objs a inside o before.symm dst node)
      · exact Std.TreeSet.mem_iff_contains.mpr
          (view (exact _ _ rfl inside) (regionOk_object (joined reached inside)))

/-! ## Finding the regions that join -/

/-- The regions reachable from `todo` that are not yet visible. -/
partial def reachable (s : Probe) (visible : Std.TreeSet Nat) (found : Std.HashSet Nat) :
    List Nat → Std.HashSet Nat
  | [] => found
  | r :: todo =>
    if visible.contains r || found.contains r then reachable s visible found todo
    else
      let targets := ((s.bindings? r).getD #[]).foldl (init := rowTargets ((s.objects? r).getD #[])) fun acc b =>
        b.nodes.foldl (init := acc) fun out n => out.insert n.addr.region
      reachable s visible (found.insert r) (targets.toList ++ todo)

/-- The regions to which the content of a point refers. -/
def targets (s : Probe) : Point → List Nat
  | .binding a => (s.cellAt a).toList.flatMap fun b => b.nodes.map (·.addr.region)
  | .object a => (s.objAt a).toList.flatMap fun o => o.nodes.map (·.addr.region)
  | _ => []

end Debundle.Checker.Footprint
end
