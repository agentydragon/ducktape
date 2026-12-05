import EsmSplit.CoreJS.Reachability
import Std.Data.HashMap.Lemmas
import Std.Data.HashSet.Lemmas

/-! # Incoming edges of a linked state

Index the edges of one state by target record and target region, so a check
about the records that reach a region costs their incoming edges instead of a
pass over the heap. The index is proposed, then checked complete once.

An opaque statement hands each function it makes the same list of cells, often
every binding of its module: tens of thousands of functions times tens of
thousands of cells. The index keeps one group per such list instead of an edge
per function and cell. -/

namespace CoreJS.LinkedBehavior

/-- An opaque function's cells. -/
def _root_.CoreJS.Code.opaqueCells? : Code → Option (List (Option Addr))
  | .opaque _ _ cells _ => some cells
  | _ => none

/-- `Code.nodes`, except an opaque function's cells. -/
def _root_.CoreJS.Code.plainNodes : Code → List HeapNode
  | .opaque .. => []
  | c => c.nodes

/-- `Obj.nodes`, except an opaque function's cells. -/
def _root_.CoreJS.Obj.plainNodes (o : Obj) : List HeapNode :=
  o.proto.toList.map HeapNode.obj ++ o.props.flatMap (fun p => p.2.nodes) ++
    o.code.toList.flatMap Code.plainNodes ++
    o.promise.toList.flatMap PromiseSlot.nodes

theorem _root_.CoreJS.Obj.mem_nodes {o : Obj} {n : HeapNode} (h : n ∈ o.nodes) :
    n ∈ o.plainNodes ∨
      ∃ cells a, o.code.bind Code.opaqueCells? = some cells ∧ some a ∈ cells ∧ n = .cell a := by
  rcases o with ⟨proto, props, code, array, regexp, frozen, promise⟩
  cases code with
  | none => exact .inl (by simpa [Obj.nodes, Obj.plainNodes] using h)
  | some c =>
    cases c with
    | «opaque» code part cells constructor =>
      simp only [Obj.nodes, Obj.plainNodes, Option.toList_some, List.flatMap_cons,
        List.flatMap_nil, List.append_nil, Code.nodes, Code.plainNodes, List.mem_append] at h ⊢
      rcases h with (h | h) | h
      · exact .inl (.inl h)
      · obtain ⟨x, hx, hm⟩ := List.mem_filterMap.mp h
        cases x with
        | none => cases hm
        | some a =>
          cases hm
          exact .inr ⟨cells, a, rfl, hx, rfl⟩
      · exact .inl (.inr h)
    | _ => exact .inl (by simpa [Obj.nodes, Obj.plainNodes, Code.plainNodes] using h)

/-- The functions one opaque cell list was handed to, with the list's cells and regions. -/
structure OpaqueGroup where
  cells : List (Option Addr)
  addrs : Std.HashSet Addr
  regions : Std.HashSet Nat
  members : Std.HashSet HeapNode

/-- Every cell of the list is in `addrs`, with its region in `regions`. -/
def OpaqueGroup.covered (g : OpaqueGroup) (cells : List (Option Addr)) : Bool :=
  cells.all fun c => c.all fun a => g.addrs.contains a && g.regions.contains a.region

/-- The sources of every edge of one state outside opaque cell lists, by target
record and by target region, and the opaque cell lists by group. -/
structure Incoming where
  byNode : Std.HashMap HeapNode (Std.HashSet HeapNode)
  byRegion : Std.HashMap Nat (Std.HashSet HeapNode)
  groups : Array OpaqueGroup
  groupOf : Std.HashMap HeapNode Nat

def Incoming.toNode (idx : Incoming) (dst : HeapNode) : Std.HashSet HeapNode :=
  idx.byNode.getD dst {}

def Incoming.toRegion (idx : Incoming) (q : Nat) : Std.HashSet HeapNode :=
  idx.byRegion.getD q {}

private def Incoming.Listed (idx : Incoming) (src dst : HeapNode) : Prop :=
  src ∈ idx.toNode dst ∧ src ∈ idx.toRegion dst.addr.region

/-- Every edge of `s` is listed under its target and its target's region, or
belongs to an opaque group that covers its target. -/
structure Incoming.Complete {w} (s : State w) (idx : Incoming) : Prop where
  obj : ∀ a o dst, s.objAt a = some o → dst ∈ o.plainNodes → idx.Listed (.obj a) dst
  cell : ∀ a b dst, s.cellAt a = some b → dst ∈ b.nodes → idx.Listed (.cell a) dst
  functions : ∀ a o cells c, s.objAt a = some o → o.code.bind Code.opaqueCells? = some cells →
    some c ∈ cells →
      ∃ g ∈ idx.groups, HeapNode.obj a ∈ g.members ∧ c ∈ g.addrs ∧ c.region ∈ g.regions

theorem Incoming.Complete.edge {w} {s : State w} {idx : Incoming} (complete : idx.Complete s)
    {src dst : HeapNode} (edge : Edge s src dst) :
    idx.Listed src dst ∨
      ∃ a c, src = .obj a ∧ dst = .cell c ∧
        ∃ g ∈ idx.groups, src ∈ g.members ∧ c ∈ g.addrs ∧ c.region ∈ g.regions := by
  cases edge with
  | obj ho hm =>
    rcases Obj.mem_nodes hm with plain | ⟨cells, c, hc, hin, rfl⟩
    · exact .inl (complete.obj _ _ _ ho plain)
    · exact .inr ⟨_, c, rfl, rfl, complete.functions _ _ cells c ho hc hin⟩
  | cell hb hm => exact .inl (complete.cell _ _ _ hb hm)

private def Incoming.addRows {α} (rows : Array (Array α)) (node : Addr → HeapNode)
    (edges : α → List HeapNode) (byNode : Std.HashMap HeapNode (Std.HashSet HeapNode))
    (byRegion : Std.HashMap Nat (Std.HashSet HeapNode)) :
    Std.HashMap HeapNode (Std.HashSet HeapNode) × Std.HashMap Nat (Std.HashSet HeapNode) :=
  Id.run do
    let mut byNode := byNode
    let mut byRegion := byRegion
    for (row, region) in rows.zipIdx do
      for (item, index) in row.zipIdx do
        let src := node ⟨region, index⟩
        for dst in edges item do
          byNode := byNode.alter dst fun set => some ((set.getD {}).insert src)
          byRegion := byRegion.alter dst.addr.region fun set => some ((set.getD {}).insert src)
    return (byNode, byRegion)

/-- Group opaque functions by statement (`code`), splitting a statement whose
functions hold different lists. -/
private def Incoming.addGroups {w} (s : State w) : Array OpaqueGroup × Std.HashMap HeapNode Nat :=
  Id.run do
    let mut groups : Array OpaqueGroup := #[]
    let mut groupOf : Std.HashMap HeapNode Nat := {}
    let mut byCode : Std.HashMap Nat (List Nat) := {}
    for (row, region) in s.heap.zipIdx do
      for (o, index) in row.zipIdx do
        let some (.opaque code _ cells _) := o.code | continue
        let x := HeapNode.obj ⟨region, index⟩
        let same (i : Nat) : Bool := match groups[i]? with
          | some g => withPtrEq cells g.cells (fun _ => cells == g.cells) (fun h => by simp [h])
          | none => false
        match (byCode.getD code []).find? same with
        | some i =>
          groups := groups.modify i fun g => { g with members := g.members.insert x }
          groupOf := groupOf.insert x i
        | none =>
          let i := groups.size
          let addrs := cells.foldl (fun set c => c.elim set set.insert) {}
          let regions := cells.foldl (fun set c => c.elim set (set.insert ·.region)) {}
          groups := groups.push { cells, addrs, regions, members := {x} }
          groupOf := groupOf.insert x i
          byCode := byCode.insert code (i :: byCode.getD code [])
    return (groups, groupOf)

/-- Propose the index of `s`; `Incoming.complete?` checks it. -/
def Incoming.of {w} (s : State w) : Incoming :=
  let (byNode, byRegion) := Incoming.addRows s.heap .obj Obj.plainNodes {} {}
  let (byNode, byRegion) := Incoming.addRows s.cells .cell Binding.nodes byNode byRegion
  let (groups, groupOf) := Incoming.addGroups s
  ⟨byNode, byRegion, groups, groupOf⟩

private def edgesAll {α} (rows : Array (Array α)) (node : Addr → HeapNode)
    (edges : α → List HeapNode) (ok : HeapNode → HeapNode → Bool) : Bool :=
  rows.zipIdx.all fun (row, region) =>
    row.zipIdx.all fun (item, index) => (edges item).all (ok (node ⟨region, index⟩))

private theorem edgesAll_sound {α} {rows : Array (Array α)} {node edges ok}
    (checked : edgesAll rows node edges ok = true) {a : Addr} {item : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some item) :
    ∀ dst ∈ edges item, ok (node a) dst = true := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  have allRows := Array.all_eq_true_iff_forall_mem.mp checked
  have allItems := allRows (row, a.region) (Array.mem_zipIdx_iff_getElem?.2 hr)
  have entry :=
    Array.all_eq_true_iff_forall_mem.mp allItems (item, a.index)
      (Array.mem_zipIdx_iff_getElem?.2 hi)
  simpa [List.all_eq_true] using entry

private def objectsAll (rows : Array (Array Obj)) (ok : Addr → Obj → Bool) : Bool :=
  rows.zipIdx.all fun (row, region) => row.zipIdx.all fun (o, index) => ok ⟨region, index⟩ o

private theorem objectsAll_sound {w} {s : State w} {ok}
    (checked : objectsAll s.heap ok = true) {a : Addr} {o : Obj} (found : s.objAt a = some o) :
    ok a o = true := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  have allRows := Array.all_eq_true_iff_forall_mem.mp checked
  have allItems := allRows (row, a.region) (Array.mem_zipIdx_iff_getElem?.2 hr)
  exact Array.all_eq_true_iff_forall_mem.mp allItems (o, a.index)
    (Array.mem_zipIdx_iff_getElem?.2 hi)

private def Incoming.listed (idx : Incoming) (src dst : HeapNode) : Bool :=
  (idx.toNode dst).contains src && (idx.toRegion dst.addr.region).contains src

private theorem Incoming.listed_sound {idx : Incoming} {src dst : HeapNode}
    (h : idx.listed src dst = true) : idx.Listed src dst := by
  simp only [Incoming.listed, Bool.and_eq_true] at h
  exact ⟨Std.HashSet.mem_iff_contains.mpr h.1, Std.HashSet.mem_iff_contains.mpr h.2⟩

/-- An opaque function's group holds it and covers its cells. Each group's own
list is covered (`groups`), so a function holding that very list (most do)
costs a pointer comparison. -/
private def Incoming.opaqueOk (idx : Incoming)
    (groups : (idx.groups.all fun g => g.covered g.cells) = true) (a : Addr) (o : Obj) : Bool :=
  match o.code.bind Code.opaqueCells? with
  | none => true
  | some cells =>
    (idx.groupOf[HeapNode.obj a]?).any fun i =>
      if hi : i < idx.groups.size then
        (idx.groups[i]).members.contains (.obj a) &&
          withPtrEq cells idx.groups[i].cells (fun _ => idx.groups[i].covered cells)
            (fun h => by
              rw [h]
              exact Array.all_eq_true.mp groups i hi)
      else
        false

private theorem Incoming.opaqueOk_sound {idx : Incoming} {groups} {a : Addr} {o : Obj}
    (h : idx.opaqueOk groups a o = true) {cells : List (Option Addr)} {c : Addr}
    (hc : o.code.bind Code.opaqueCells? = some cells) (hin : some c ∈ cells) :
    ∃ g ∈ idx.groups, HeapNode.obj a ∈ g.members ∧ c ∈ g.addrs ∧ c.region ∈ g.regions := by
  simp only [Incoming.opaqueOk, hc, Option.any_eq_true] at h
  obtain ⟨i, -, h⟩ := h
  by_cases hi : i < idx.groups.size
  · simp only [hi, ↓reduceDIte] at h
    unfold withPtrEq at h
    simp only [Bool.and_eq_true] at h
    obtain ⟨member, covered⟩ := h
    have ok := List.all_eq_true.mp covered (some c) hin
    simp only [Option.all_some, Bool.and_eq_true] at ok
    exact ⟨idx.groups[i], Array.getElem_mem hi, Std.HashSet.mem_iff_contains.mpr member,
      Std.HashSet.mem_iff_contains.mpr ok.1, Std.HashSet.mem_iff_contains.mpr ok.2⟩
  · simp only [hi, ↓reduceDIte] at h
    cases h

/-- Check that `idx` lists every edge of `s`. -/
def Incoming.complete? {w} (s : State w) (idx : Incoming) : Option (PLift (idx.Complete s)) :=
  if groups : idx.groups.all (fun g => g.covered g.cells) = true then
    if h : (edgesAll s.heap .obj Obj.plainNodes idx.listed &&
        edgesAll s.cells .cell Binding.nodes idx.listed &&
        objectsAll s.heap (idx.opaqueOk groups)) = true then
      have h' := h
      some ⟨{
        obj := fun a o dst ho hm => by
          simp only [Bool.and_eq_true] at h'
          exact Incoming.listed_sound (edgesAll_sound h'.1.1 ho dst hm)
        cell := fun a b dst hb hm => by
          simp only [Bool.and_eq_true] at h'
          exact Incoming.listed_sound (edgesAll_sound h'.1.2 hb dst hm)
        functions := fun a o cells c ho hc hin => by
          simp only [Bool.and_eq_true] at h'
          exact Incoming.opaqueOk_sound (objectsAll_sound h'.2 ho) hc hin }⟩
    else
      none
  else
    none

/-- The incoming-edge index of a linked state, checked complete. -/
structure CheckedIncoming {w} (ready : State w) where
  idx : Incoming
  complete : idx.Complete ready

def CheckedIncoming.of? {w} (ready : State w) : Option (CheckedIncoming ready) :=
  let idx := Incoming.of ready
  (idx.complete? ready).map fun ⟨complete⟩ => ⟨idx, complete⟩

/-- The sources of edges into `dst`, as the index proposes them. -/
def Incoming.sources (idx : Incoming) (dst : HeapNode) : Array HeapNode :=
  let plain := (idx.toNode dst).toArray
  match dst with
  | .cell c => idx.groups.foldl (fun acc g =>
      if g.addrs.contains c then acc ++ g.members.toArray else acc) plain
  | .obj _ => plain

/-- Walk backward from the sources of edges into region `r`, collecting every
record outside it with a path into it. Stops at the first record `root` holds. -/
partial def Incoming.backward (idx : Incoming) (r : Nat) (root : HeapNode → Bool)
    (stack : Array HeapNode) (bad : Std.HashSet HeapNode) : Option (Std.HashSet HeapNode) :=
  match stack.back? with
  | none => some bad
  | some node =>
    let stack := stack.pop
    if node.addr.region == r || bad.contains node then idx.backward r root stack bad
    else if root node then none
    else idx.backward r root (stack ++ idx.sources node) (bad.insert node)

/-- No edge enters region `r` from outside it. -/
def CheckedIncoming.sealed? {w} {ready : State w} (index : CheckedIncoming ready) (r : Nat) :
    Option (PLift (∀ src dst, Edge ready src dst → dst.addr.region = r → src.addr.region = r)) :=
  if h : ((index.idx.toRegion r).toList.all (·.addr.region == r) &&
      index.idx.groups.all fun g => !g.regions.contains r ||
        g.members.toList.all (·.addr.region == r)) = true then by
    simp only [Bool.and_eq_true] at h
    obtain ⟨plain, groups⟩ := h
    refine some ⟨fun src dst edge hdst => ?_⟩
    rcases index.complete.edge edge with ⟨-, region⟩ | ⟨a, c, rfl, rfl, g, hg, member, -, hr⟩
    · rw [hdst] at region
      exact beq_iff_eq.mp (List.all_eq_true.mp plain src (Std.HashSet.mem_toList.mpr region))
    · have ok := Array.all_eq_true_iff_forall_mem.mp groups g hg
      simp only [Bool.or_eq_true, Bool.not_eq_true'] at ok
      rcases ok with none | all
      · simp only [HeapNode.addr] at hdst
        rw [hdst] at hr
        rw [Std.HashSet.mem_iff_contains.mp hr] at none
        cases none
      · exact beq_iff_eq.mp (List.all_eq_true.mp all _ (Std.HashSet.mem_toList.mpr member))
  else
    none

/-- The records `node` points to in `s`. -/
def _root_.CoreJS.HeapNode.targets {w} (s : State w) : HeapNode → List HeapNode
  | .obj a => ((s.objAt a).map Obj.nodes).getD []
  | .cell a => ((s.cellAt a).map Binding.nodes).getD []

/-- A record outside region `r` that points into it, as the index proposes and
`s` confirms. -/
def CheckedIncoming.exposed {w} {ready : State w} (index : CheckedIncoming ready) (r : Nat) :
    Bool :=
  let confirmed (x : HeapNode) : Bool :=
    x.addr.region != r && (x.targets ready).any (·.addr.region == r)
  (index.idx.toRegion r).toList.any confirmed ||
    index.idx.groups.any fun g => g.regions.contains r && g.members.toList.any confirmed

end CoreJS.LinkedBehavior
