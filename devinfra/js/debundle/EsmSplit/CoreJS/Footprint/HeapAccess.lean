module

public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.Footprint.HeapGraph
public import EsmSplit.CoreJS.Observation.HostObservation

@[expose] public section

/-!
# What an opaque request can reach

Objects and bindings occupy separate stores, even when their numeric addresses coincide. The graph follows every
stored pointer, including accessors and closure captures. Its roots are the supplied bindings and previously handed
objects. These roots suffice for binding requests and own keys; operations that introduce built-in objects need
additional roots. No assertion about callback execution or prototype-search fuel is made here.
-/

namespace CoreJS

variable {W : World}

/-- Least reachability closure, rooted only in the capabilities this request family actually uses. -/
inductive Reachable (s : State W) (cells : List (Option Addr)) : HeapNode → Prop where
  | handed {a} : a ∈ s.world.handed → Reachable s cells (.obj a)
  | supplied {a} : some a ∈ cells → Reachable s cells (.cell a)
  | edge {a b} : Reachable s cells a → Edge s a b → Reachable s cells b

/-- Either side of a stored entry may be the only path to another object. -/
theorem Reachable.mapEntry {s : State W} {cells : List (Option Addr)} {a : Addr} {o : Obj}
    {entries : List (SetKey × Val)} {entry : SetKey × Val} (root : Reachable s cells (.obj a))
    (atMap : s.objAt a = some o) (found : o.mapData = some entries) (mem : entry ∈ entries)
    {node : HeapNode} (edge : node ∈ entry.1.val.nodes ∨ node ∈ entry.2.nodes) :
    Reachable s cells node :=
  root.edge (.obj atMap (Obj.mapEntry_nodes found mem edge))

/-- A closed envelope of reachable nodes. Keeping this witness fixed makes mutation proofs compositional. -/
structure Access (cells : List (Option Addr)) (A : HeapNode → Prop) (s : State W) : Prop where
  handed : ∀ a ∈ s.world.handed, A (.obj a)
  supplied : ∀ a, some a ∈ cells → A (.cell a)
  closed : ∀ a b, A a → Edge s a b → A b

private def rowNodes (rows : Array (Array α)) (nodes : α → List HeapNode) : List HeapNode :=
  rows.toList.flatMap fun row => row.toList.flatMap nodes

private theorem mem_rowNodes {rows : Array (Array α)} {nodes : α → List HeapNode} {a : Addr}
    (found : (rows[a.region]?).bind (·[a.index]?) = some x) (mem : node ∈ nodes x) :
    node ∈ rowNodes rows nodes := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  exact List.mem_flatMap.mpr ⟨row, Array.mem_toList_iff.mpr (Array.mem_of_getElem? hr),
    List.mem_flatMap.mpr ⟨x, Array.mem_toList_iff.mpr (Array.mem_of_getElem? hi), mem⟩⟩

/-- Even a malformed input contains only finitely many region references. Protecting a region
outside them all discharges the frame premises without requiring any inaccessible input cell. -/
theorem existsUnusedRegion (s : State W) (roots : List HeapNode) :
    ∃ r, r ≠ 0 ∧ s.region ≠ r ∧
      (∀ n ∈ roots, n.addr.region ≠ r) ∧ Access [] (fun n => n.addr.region ≠ r) s := by
  let refs := roots ++ s.world.handed.toList.map HeapNode.obj ++
    rowNodes s.heap Obj.nodes ++ rowNodes s.cells Binding.nodes
  let regions := s.region :: refs.map (fun n => n.addr.region)
  let r := regions.max?.getD 0 + 1
  have outside (i : Nat) (hi : i ∈ regions) : i ≠ r :=
    Nat.ne_of_lt (Nat.lt_succ_of_le (List.le_max?_getD_of_mem hi))
  have safe (n : HeapNode) (h : n ∈ refs) : n.addr.region ≠ r :=
    outside _ (List.mem_cons_of_mem _ (List.mem_map.mpr ⟨n, h, rfl⟩))
  refine ⟨r, Nat.succ_ne_zero _, outside _ List.mem_cons_self, ?_, ?_⟩
  · intro n hn; exact safe n (by simp [refs, hn])
  · refine ⟨?_, by simp, ?_⟩
    · intro a ha; exact safe (.obj a) (by simp [refs, ha])
    · intro _ dst _ edge
      cases edge with
      | obj found mem => exact safe dst (by simp [refs, mem_rowNodes found mem])
      | cell found mem => exact safe dst (by simp [refs, mem_rowNodes found mem])

/-- Transport a closed envelope when every target edge from an envelope node
also exists in the source graph. Unrelated rows may change; destination handed
objects must be roots of the envelope. -/
theorem Access.transport {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    {V : World} {t : State V} (access : Access cells A s)
    (handed : ∀ a ∈ t.world.handed, A (.obj a))
    (edges : ∀ src dst, A src → Edge t src dst → Edge s src dst) :
    Access cells A t := by
  refine ⟨handed, access.supplied, ?_⟩
  intro src dst hsrc edge
  exact access.closed _ _ hsrc (edges src dst hsrc edge)

/-- Popping a job or reporting an exception leaves heap edges intact.
Reachability of the new checkpoint roots is a separate obligation. -/
theorem Access.withCheckpoint {W cells A} {s : State W} (access : Access cells A s)
    (jobs : Array Job) (errors : Array Val) :
    Access cells A { s with jobs, microtaskErrors := errors } := by
  refine access.transport ?_ ?_
  · exact access.handed
  intro _ _ _ edge
  cases edge with
  | obj found mem => exact .obj found mem
  | cell found mem => exact .cell found mem

/-- Replacing the supplied binding roots keeps the same graph envelope. -/
theorem Access.withCells {cells other : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (access : Access cells A s) (roots : ∀ a, some a ∈ other → A (.cell a)) : Access other A s :=
  ⟨access.handed, roots, access.closed⟩

/-- Selecting an allocation region leaves the stored graph and its roots intact. -/
theorem Access.withRegion {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (access : Access cells A s) (region : Nat) : Access cells A { s with region := region } := by
  apply access.transport (by simpa using access.handed)
  intro src dst hsrc edge
  cases edge with
  | obj ho hn => exact .obj (by simpa [State.objAt] using ho) hn
  | cell hc hn => exact .cell (by simpa [State.cellAt] using hc) hn

/-- Enumerate the allocated records by their real addresses. -/
def rowsCheck (rows : Array (Array α)) (check : Addr → α → Bool) : Bool :=
  rows.zipIdx.all fun (row, region) => row.zipIdx.all fun (item, index) => check ⟨region, index⟩ item

theorem rowsCheck_entry {rows : Array (Array α)} {check}
    (ok : rowsCheck rows check = true) {a : Addr} {item : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some item) : check a item = true := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  have allRows := Array.all_eq_true_iff_forall_mem.mp ok
  have allItems := allRows (row, a.region) (Array.mem_zipIdx_iff_getElem?.2 hr)
  exact Array.all_eq_true_iff_forall_mem.mp allItems (item, a.index)
    (Array.mem_zipIdx_iff_getElem?.2 hi)

def rowsClosed (rows : Array (Array α)) (node : Addr → HeapNode) (edges : α → List HeapNode)
    (allowed : HeapNode → Bool) : Bool :=
  rowsCheck rows fun a item => !allowed (node a) || (edges item).all allowed

private theorem rowsClosed_edges {rows : Array (Array α)} {node edges allowed}
    (ok : rowsClosed rows node edges allowed = true) {a : Addr} {item : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some item) (src : allowed (node a) = true) :
    ∀ n ∈ edges item, allowed n = true := by
  simpa [src, List.all_eq_true] using rowsCheck_entry ok found

private theorem rowsClosed_of_edges {rows : Array (Array α)} {node edges allowed}
    (closed :
      ∀ (a : Addr) item,
        (rows[a.region]?).bind (·[a.index]?) = some item →
          allowed (node a) = true → ∀ n ∈ edges item, allowed n = true) :
    rowsClosed rows node edges allowed = true := by
  unfold rowsClosed rowsCheck
  apply Array.all_eq_true_iff_forall_mem.mpr
  intro (row, region) hrow
  apply Array.all_eq_true_iff_forall_mem.mpr
  intro (item, index) hitem
  have hr : rows[region]? = some row := Array.mem_zipIdx_iff_getElem?.1 hrow
  have hi : row[index]? = some item := Array.mem_zipIdx_iff_getElem?.1 hitem
  cases h : allowed (node ⟨region, index⟩) with
  | false => simp [h]
  | true =>
    simp only [h, Bool.not_true, Bool.false_or]
    exact List.all_eq_true.mpr (closed ⟨region, index⟩ item (by simp [hr, hi]) h)

/-- Check the actual handed and supplied capabilities and all outgoing edges in a concrete heap.
The world's private state is never inspected, so the same check works on a linked state for arbitrary worlds. -/
def accessOk (s : State W) (cells : List (Option Addr)) (allowed : HeapNode → Bool) : Bool :=
  s.world.handed.all (fun a => allowed (.obj a)) &&
    cells.all (fun cell => cell.all (fun a => allowed (.cell a))) &&
    rowsClosed s.heap .obj Obj.nodes allowed &&
    rowsClosed s.cells .cell Binding.nodes allowed

def accessOkFused (s : State W) (cells : List (Option Addr)) (allowed : HeapNode → Bool) :
    Bool :=
  s.world.handed.all (fun a => allowed (.obj a)) &&
    cells.all (fun cell => cell.all (fun a => allowed (.cell a))) &&
    rowsCheck s.heap (fun a obj => !allowed (.obj a) || obj.allNodes allowed) &&
    rowsClosed s.cells .cell Binding.nodes allowed

@[csimp]
theorem accessOk_eq_fused : @accessOk = @accessOkFused := by
  funext w s cells allowed
  simp [accessOk, accessOkFused, rowsClosed, Obj.allNodes_eq]

theorem accessOk_sound {s : State W} {cells allowed} (ok : accessOk s cells allowed = true) :
    Access cells (fun n => allowed n = true) s := by
  simp only [accessOk, Bool.and_eq_true] at ok
  obtain ⟨⟨⟨handed, supplied⟩, objects⟩, bindings⟩ := ok
  refine ⟨Array.all_eq_true_iff_forall_mem.mp handed, ?_, ?_⟩
  · intro a ha; exact List.all_eq_true.mp supplied (some a) ha
  · intro src dst hsrc edge
    cases edge with
    | obj ho hm => exact rowsClosed_edges objects ho hsrc _ hm
    | cell hc hm => exact rowsClosed_edges bindings hc hsrc _ hm

theorem accessOk_iff {s : State W} {cells allowed} :
    accessOk s cells allowed = true ↔ Access cells (fun n => allowed n = true) s := by
  refine ⟨accessOk_sound, fun hs => ?_⟩
  simp only [accessOk, Bool.and_eq_true]
  refine ⟨⟨⟨Array.all_eq_true_iff_forall_mem.mpr hs.handed, List.all_eq_true.mpr ?_⟩, ?_⟩, ?_⟩
  · intro cell hc;
    cases cell with
    | none => rfl
    | some a => exact hs.supplied a hc
  · exact rowsClosed_of_edges fun _ _ ho ha _ hm => hs.closed _ _ ha (.obj ho hm)
  · exact rowsClosed_of_edges fun _ _ hc ha _ hm => hs.closed _ _ ha (.cell hc hm)

def SafeVal (A : HeapNode → Prop) (v : Val) : Prop :=
  ∀ node ∈ v.nodes, A node

theorem safeVal_obj {A : HeapNode → Prop} {a : Addr} : SafeVal A (.obj a) ↔ A (.obj a) := by
  simp [SafeVal, Val.nodes]

/-- Decoding leaves the state unchanged. Only a handed handle can
name an object; a missing handle stops the request. -/
theorem Access.decode {cells A} {s : State W} (access : Access cells A s) (w : WVal) :
    (∃ v, fromW w s = .ok v s ∧ SafeVal A v) ∨ ∃ why, fromW w s = .unknown why s := by
  cases w with
  | handle k =>
    simp only [fromW]
    split
    · rename_i a found
      exact .inl ⟨_, rfl, safeVal_obj.2 (access.handed a (Array.mem_of_getElem? found))⟩
    · exact .inr ⟨_, rfl⟩
  | prim p => exact .inl ⟨_, rfl, by cases p <;> simp [SafeVal, Primitive.val, Val.nodes]⟩
  | error | host | wellKnownSymbol => exact .inl ⟨_, rfl, by simp [SafeVal, Val.nodes]⟩

theorem Access.reachable {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) {node : HeapNode} (hr : Reachable s cells node) : A node := by
  induction hr with
  | handed ha => exact h.handed _ ha
  | supplied ha => exact h.supplied _ ha
  | edge _ he ih => exact h.closed _ _ ih he

theorem access_reachable (s : State W) (cells : List (Option Addr)) :
    Access cells (Reachable s cells) s :=
  ⟨fun _ h => .handed h, fun _ h => .supplied h, fun _ _ h e => .edge h e⟩

/-- Writing any value, including an object reference, into an unreachable
binding preserves both reachability and the contents of all reachable cells. -/
theorem Reachable.assign_unreachable {cells : List (Option Addr)} {s : State W} {a : Addr}
    (hidden : ¬Reachable s cells (.cell a)) (v : Val) :
    (∀ node, Reachable (s.assign a v) cells node ↔ Reachable s cells node) ∧
    (∀ b, Reachable s cells (.cell b) → (s.assign a v).cellAt b = s.cellAt b) := by
  have stable : ∀ b, Reachable s cells (.cell b) → (s.assign a v).cellAt b = s.cellAt b := by
    intro b reached
    exact State.cellAt_assign_other s a v b fun h => hidden (h ▸ reached)
  have back : Access cells (Reachable s cells) (s.assign a v) := by
    apply (access_reachable s cells).transport (t := s.assign a v) (fun _ h => .handed h)
    intro src dst reached edge
    cases edge with
    | obj found mem => exact .obj found mem
    | cell found mem => exact .cell ((stable _ reached).symm.trans found) mem
  have forward : Access cells (Reachable (s.assign a v) cells) s := by
    apply (access_reachable (s.assign a v) cells).transport (t := s) (fun _ h => .handed h)
    intro src dst reached edge
    cases edge with
    | obj found mem => exact .obj found mem
    | cell found mem => exact .cell ((stable _ (back.reachable reached)).trans found) mem
  exact ⟨fun _ => ⟨back.reachable, forward.reachable⟩, stable⟩

theorem Access.value {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) {a : Addr} {b : Binding} {v : Val} (ha : A (.cell a))
    (hb : s.cellAt a = some b) (hv : b.value = some v) : SafeVal A v := by
  intro node hn
  apply h.closed (.cell a) node ha
  apply Edge.cell hb
  simpa only [Binding.nodes, hv, Option.toList_some, List.flatMap_cons, List.flatMap_nil,
    List.append_nil] using hn

/-- Updating only the world's private state or its handle table does not change graph edges. -/
theorem Access.world {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) (host : Host W) (hh : ∀ a ∈ host.handed, A (.obj a)) :
    Access cells A { s with world := host } := by
  apply h.transport hh
  intro src dst hsrc edge
  cases edge with
  | obj ho hn => exact .obj (by simpa [State.objAt] using ho) hn
  | cell hc hn => exact .cell (by simpa [State.cellAt] using hc) hn

/-- Writing a reachable value into a reachable binding keeps the same closed envelope. -/
theorem Access.assign {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) (a : Addr) (v : Val) (hv : SafeVal A v) :
    Access cells A (s.assign a v) := by
  refine ⟨h.handed, h.supplied, fun node target hn he => ?_⟩
  cases he with
  | obj ho hm => exact h.closed _ _ hn (.obj ho hm)
  | @cell c binding target hb hm =>
    by_cases hc : c = a
    · subst c
      rw [State.cellAt_assign_self] at hb
      cases hcell : s.cellAt a with
      | none => simp [hcell] at hb
      | some b =>
        simp only [hcell, Option.map_some, Option.some.injEq] at hb
        subst hb
        exact hv target (by simpa [Binding.nodes] using hm)
    · rw [State.cellAt_assign_other _ _ _ _ hc] at hb
      exact h.closed _ _ hn (.cell hb hm)

namespace LinkedBehavior

/-- Every exposed node lies in a closed envelope that holds the realm and the thrown value. -/
theorem Exposed.envelope {A : HeapNode → Prop} {t : State W} {v : Val} (access : Access [] A t)
    (realm : ∀ node : HeapNode, node.addr.region = 0 → A node)
    (safe : SafeVal A v) {node : HeapNode} (h : Exposed t v node) : A node := by
  induction h with
  | realm zero => exact realm _ zero
  | handed ha => exact access.handed _ ha
  | thrown hn => exact safe _ hn
  | edge _ he ih => exact access.closed _ _ ih he

end LinkedBehavior

end CoreJS

end
