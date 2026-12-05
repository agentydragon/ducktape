import EsmSplit.CoreJS.HiddenRegion
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.ThrowEquivalent

/-! Move an allocating pivot ahead of units that cannot reach the rows
observing its region. The units that run before the pivot has crossed stay in
an envelope `A` that excludes the pivot's region; rows outside `A`, such as
the hoisted functions of a module that evaluates later, may point into it. -/

namespace CoreJS.LinkedBehavior

variable {W : World}

theorem Access.linkState {w cells A} {s : State World.probe} (access : Access cells A s) :
    Access cells A (linkState w display s) := by
  refine ⟨access.handed, access.supplied, ?_⟩
  intro src dst hsrc edge
  cases edge with
  | obj ho hm => exact access.closed _ _ hsrc (.obj ho hm)
  | cell hc hm => exact access.closed _ _ hsrc (.cell hc hm)

theorem Access.withRegion {w cells A} {s : State w} (access : Access cells A s) (k : Nat) :
    Access cells A { s with region := k } := by
  refine ⟨access.handed, access.supplied, ?_⟩
  intro src dst hsrc edge
  cases edge with
  | obj ho hm => exact access.closed _ _ hsrc (.obj ho hm)
  | cell hc hm => exact access.closed _ _ hsrc (.cell hc hm)

/-- Every record of region `g` lies in `A`, so a unit running there allocates inside it. -/
def Admits (A : HeapNode → Prop) (g : Nat) : Prop :=
  ∀ a : Addr, a.region = g → A (.obj a) ∧ A (.cell a)

/-- The window (`pre`, `crossed`) runs inside a closed envelope `A` that
excludes the pivot's region and holds the intrinsic objects. -/
structure KeptPivot (ready : State W) (pre crossed : List LinkedUnit) (pivot : LinkedUnit)
    (A : HeapNode → Prop) : Prop where
  access : Access [] A ready
  away : ∀ node, A node → node.addr.region ≠ pivot.id + 1
  intrinsic : ∀ i, A (.obj ⟨0, i⟩)
  scope :
    ∀ u ∈ pre ++ crossed,
      u.id ≠ pivot.id ∧ Admits A (u.id + 1) ∧ ∀ node ∈ (u.env.capture u.stmt.free).nodes, A node

theorem KeptPivot.forWorld {ready : State World.probe} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) (w : World) (display : Display) :
    KeptPivot (linkState w display ready) pre crossed pivot A :=
  ⟨Access.linkState checks.access, checks.away, checks.intrinsic, checks.scope⟩

/-- The maximal envelope: everything outside the pivot's region. -/
theorem CheckedPivot.kept {ready : State W} {pre crossed pivot}
    (checks : CheckedPivot ready pre crossed pivot) :
    KeptPivot ready pre crossed pivot (Outside (pivot.id + 1)) where
  access := checks.access
  away := (unprotected_away _ _).region
  intrinsic _ := show 0 ≠ pivot.id + 1 by omega
  scope u hu := by
    obtain ⟨away, captured⟩ := checks.scope u hu
    refine ⟨fun eq => away (by rw [eq]), fun a ha => ⟨?_, ?_, fun h => h⟩, captured⟩
    · show a.region ≠ pivot.id + 1
      rw [ha]; exact away
    · show a.region ≠ pivot.id + 1
      rw [ha]; exact away

theorem KeptPivot.frame {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) (n : Nat) {u : LinkedUnit}
    (hu : u ∈ pre ++ crossed) :
    ReachFrame (Admits A) (pivot.id + 1) (fun _ => False) [] A (FlowSafe A)
      (execStmt n u.env u.stmt : M W Flow) := by
  have frames := evaluatorFramesIn W (G := Admits A) (r := pivot.id + 1) (R := fun _ => False)
    ⟨checks.away, fun _ _ h => h⟩ (fun a h => h.2 a rfl) checks.intrinsic n
  have step := frames.stmt [] (u.env.capture u.stmt.free) u.stmt (checks.scope u hu).2.2
  rwa [capture_faithful n u.env u.stmt u.stmt.free (fun _ h => h)] at step

theorem KeptPivot.runs {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {u : LinkedUnit} (hu : u ∈ pre ++ crossed) :
    Runs (Admits A) (pivot.id + 1) (u.id + 1) :=
  ⟨fun e => (checks.scope u hu).1 (by omega), (checks.scope u hu).2.1⟩

/-- A window unit that completes keeps the envelope and the pivot's rows, and resets the region. -/
theorem KeptPivot.step {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} {u : LinkedUnit}
    (hu : u ∈ pre ++ crossed) {t t' : State W} {f : Flow} (access : Access [] A t)
    (run : unitStep n u t = .ok f t') :
    Access [] A t' ∧ t'.heap[pivot.id + 1]? = t.heap[pivot.id + 1]? ∧
      t'.cells[pivot.id + 1]? = t.cells[pivot.id + 1]? ∧ t'.region = 0 := by
  have frame := checks.frame n hu
  refine ⟨frame.runUnit_access (checks.runs hu) access run, ?_⟩
  obtain ⟨x, hx, rfl⟩ := runUnit_ok run
  have keeps := frame.preserves { t with region := u.id + 1 } (Access.withRegion access _)
    (checks.runs hu)
  rw [hx] at keeps
  exact ⟨keeps.heap, keeps.cells, rfl⟩

theorem KeptPivot.prefix {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} :
    ∀ us : List LinkedUnit, (∀ u ∈ us, u ∈ pre ++ crossed) → ∀ s t : State W,
      Access [] A s → runUnits n us s = .ok () t →
        Access [] A t ∧ t.heap[pivot.id + 1]? = s.heap[pivot.id + 1]? ∧
          t.cells[pivot.id + 1]? = s.cells[pivot.id + 1]? ∧ (s.region = 0 → t.region = 0)
  | [], _, s, t, access, run => by cases run; exact ⟨access, rfl, rfl, id⟩
  | u :: us, mem, s, t, access, run => by
    obtain ⟨flow, mid, step, tail⟩ := bind_ok run
    obtain ⟨access', heap, cells, region⟩ := checks.step (mem u List.mem_cons_self) access step
    obtain ⟨access'', heap', cells', region'⟩ :=
      KeptPivot.prefix checks us (fun v hv => mem v (List.mem_cons_of_mem _ hv)) mid t access' tail
    exact ⟨access'', heap'.trans heap, cells'.trans cells, fun _ => region' region⟩

/-- Window units that throw keep the envelope and throw a value inside it. -/
theorem KeptPivot.throw {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} :
    ∀ us : List LinkedUnit, (∀ u ∈ us, u ∈ pre ++ crossed) → ∀ (s t : State W) (v : Val),
      Access [] A s → runUnits n us s = .throw v t → Access [] A t ∧ SafeVal A v
  | [], _, _, _, _, _, run => by cases run
  | u :: us, mem, s, t, v, access, run => by
    have hu := mem u List.mem_cons_self
    rw [runUnits_cons_apply] at run
    cases h : unitStep n u s with
    | ok f t1 =>
      rw [h] at run
      exact KeptPivot.throw checks us (fun x hx => mem x (List.mem_cons_of_mem _ hx)) t1 t v
        (checks.step hu access h).1 run
    | throw v' t' =>
      rw [h] at run
      cases run
      have hp := (checks.frame n hu).accessible _ (Access.withRegion access (u.id + 1))
        (checks.runs hu)
      unfold unitStep runUnit at h
      rw [inRegion_result] at h
      cases h' : execStmt n u.env u.stmt { s with region := u.id + 1 } with
      | throw v'' t'' =>
        rw [h'] at h hp
        cases h
        exact ⟨hp.2, hp.1⟩
      | ok _ _ => rw [h'] at h; cases h
      | unknown _ _ => rw [h'] at h; cases h
      | fuel => rw [h'] at h; cases h
    | unknown _ _ => rw [h] at run; cases run
    | fuel => rw [h] at run; cases run

/-- **Unreachable observers, normal completion.** Rows outside the envelope may
point into the pivot's region; the window never reaches them. -/
theorem keptPivot_move {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {A : HeapNode → Prop} (n : Nat) (final : State W)
    (localStep : PivotLocal W n pivot) (checks : KeptPivot ready pre crossed pivot A) :
    runUnits n (pre ++ crossed ++ [pivot] ++ suffix) ready = .ok () final ↔
      runUnits n (pre ++ [pivot] ++ crossed ++ suffix) ready = .ok () final := by
  refine runUnits_pivot_normal (G := Admits A) n final (fun _ => False) A checks.access localStep ?_
  intro u hu
  have step := checks.frame n hu
  refine ⟨(checks.scope u hu).1, (checks.scope u hu).2.1, [], by simp, step.replace,
    step.preserves, ?_⟩
  intro s access runs
  have result := step.accessible s access runs
  cases h : execStmt n u.env u.stmt s <;> rw [h] at result
  case ok v t => exact ⟨trivial, result.2⟩
  all_goals exact result

/-! ## Checking a proposed envelope -/

/-- A record by kind and the unit owning its region; region 0 holds the intrinsics. -/
def _root_.CoreJS.HeapNode.describe : HeapNode → String
  | .obj a => s!"object {a.index} of {if a.region == 0 then "the intrinsics" else s!"unit {a.region - 1}"}"
  | .cell a => s!"binding {a.index} of {if a.region == 0 then "the intrinsics" else s!"unit {a.region - 1}"}"

/-- The envelope `A` for whole regions `K` and single nodes `N`. The pivot's
region `r` is never admitted; the intrinsic region 0 always is. -/
def keptAllowed (r : Nat) (K : Std.HashSet Nat) (N : Std.HashSet HeapNode) (node : HeapNode) :
    Bool :=
  node.addr.region != r && (node.addr.region == 0 || K.contains node.addr.region || N.contains node)

/-- Check a proposed envelope. The proposal is untrusted: closure is checked
on every record of `ready`, and each window unit's region and captures against it. -/
def checkKept? {w} (ready : State w) (pre crossed : List PreparedUnit) (pivot : LinkedUnit)
    (K : Std.HashSet Nat) (N : Std.HashSet HeapNode) :
    Option
      (PLift
        (KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot
          (fun node => keptAllowed (pivot.id + 1) K N node = true))) := do
  let allowed := keptAllowed (pivot.id + 1) K N
  if access : accessOk ready [] allowed = true then
    if scope : (pre ++ crossed).all (fun u =>
        u.unit.id != pivot.id && K.contains (u.unit.id + 1) && u.nodes.get.all allowed) = true then
      return ⟨{
        access := accessOk_sound access
        away := fun node h => by
          simp only [keptAllowed, Bool.and_eq_true, bne_iff_ne] at h
          exact h.1
        intrinsic := fun i => by simp [keptAllowed, HeapNode.addr]
        scope := by
          intro u hu
          rw [← List.map_append] at hu
          obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
          have ok := List.all_eq_true.mp scope v hv
          simp only [Bool.and_eq_true, bne_iff_ne] at ok
          obtain ⟨⟨ne, hk⟩, nodes⟩ := ok
          refine ⟨ne, fun a ha => ⟨?_, ?_⟩, fun node hn => ?_⟩
          · simp [keptAllowed, HeapNode.addr, ha, hk, ne]
          · simp [keptAllowed, HeapNode.addr, ha, hk, ne]
          · exact List.all_eq_true.mp nodes node ((v.exactNodes node).mpr hn) }⟩
  none

/-- The records a node points to in `ready`. -/
private def edgesOf {w} (ready : State w) : HeapNode → List HeapNode
  | .obj a => ((ready.objAt a).map Obj.nodes).getD []
  | .cell a => ((ready.cellAt a).map Binding.nodes).getD []

private def rowNodes {w} (ready : State w) (q : Nat) : Array HeapNode :=
  ((ready.heap[q]?).getD #[]).mapIdx (fun i _ => HeapNode.obj ⟨q, i⟩) ++
    ((ready.cells[q]?).getD #[]).mapIdx (fun i _ => HeapNode.cell ⟨q, i⟩)

/-- Depth-first closure. An edge into region `r` stops it and names its source. -/
private partial def closeFrom {w} (ready : State w) (r : Nat) (stack : Array HeapNode)
    (seen : Std.HashSet HeapNode) : Except HeapNode (Std.HashSet HeapNode) :=
  match stack.back? with
  | none => .ok seen
  | some node =>
    let stack := stack.pop
    if seen.contains node then closeFrom ready r stack seen
    else
      let targets := edgesOf ready node
      match targets.find? (·.addr.region == r) with
      | some _ => .error node
      | none => closeFrom ready r (stack ++ targets.toArray) (seen.insert node)

/-- Propose the envelope for a window: its units' regions whole, plus every
record reachable from them, their captures, the handed objects and the
intrinsics. Fails with a reachable record that points into region `r`. -/
def keptEnvelope {w} (ready : State w) (window : List PreparedUnit) (r : Nat) :
    Except HeapNode (Std.HashSet Nat × Std.HashSet HeapNode) := do
  let K : Std.HashSet Nat := window.foldl (fun k u => k.insert (u.unit.id + 1)) {}
  let mut stack : Array HeapNode := rowNodes ready 0
  for q in K.toList do
    stack := stack ++ rowNodes ready q
  for a in ready.world.handed do
    stack := stack.push (.obj a)
  for u in window do
    stack := stack ++ u.nodes.get.toArray
  if let some node := stack.find? (·.addr.region == r) then
    throw node
  let N ← closeFrom ready r stack {}
  return (K, N)

/-! ## Envelopes from incoming edges

`keptEnvelope` walks forward from the window, so each pivot pays for
everything the window reaches. Instead, walk backward from the pivot's region
over `CheckedIncoming`: the records with a path into it are usually few, and
the window must reach none of them. -/

/-- The envelope: records outside region `r` with no path into it. -/
def keptAway (r : Nat) (bad : Std.HashSet HeapNode) (node : HeapNode) : Bool :=
  node.addr.region != r && !bad.contains node

private theorem keptAway_of_region {r q : Nat} {bad : Std.HashSet HeapNode}
    {regions : Std.HashSet Nat}
    (tagged : ∀ y ∈ bad.toList, regions.contains y.addr.region = true)
    (ne : q ≠ r) (clean : regions.contains q = false) {node : HeapNode}
    (hq : node.addr.region = q) : keptAway r bad node = true := by
  simp only [keptAway, Bool.and_eq_true, bne_iff_ne, Bool.not_eq_true']
  refine ⟨hq ▸ ne, ?_⟩
  cases h : bad.contains node with
  | false => rfl
  | true =>
    have := tagged node (Std.HashSet.mem_toList.mpr (Std.HashSet.mem_iff_contains.mpr h))
    rw [hq, clean] at this
    cases this

private theorem keptAway_false {r : Nat} {bad : Std.HashSet HeapNode} {node : HeapNode}
    (h : keptAway r bad node = false) : node.addr.region = r ∨ bad.contains node = true := by
  unfold keptAway at h
  cases hb : bad.contains node <;> cases hr : node.addr.region == r <;>
    simp_all [bne, beq_iff_eq]

/-- An opaque group none of whose functions is in the envelope, or whose list
holds no cell of region `r` or of `bad`. -/
private def groupAway (r : Nat) (bad : Std.HashSet HeapNode) (g : OpaqueGroup) : Bool :=
  g.members.toList.all (fun x => !keptAway r bad x) ||
    (!g.regions.contains r &&
      bad.toList.all fun y => match y with
        | .cell c => !g.addrs.contains c
        | .obj _ => true)

/-- Check the envelope `keptAway r bad` for a window. `bad` and `regions` are
untrusted: closure follows from the complete index, and `regions` must tag every
record of `bad`. -/
def CheckedIncoming.checkAway? {w} {ready : State w} (index : CheckedIncoming ready)
    (pre crossed : List PreparedUnit) (pivot : LinkedUnit) (bad : Std.HashSet HeapNode)
    (regions : Std.HashSet Nat) :
    Option
      (PLift
        (KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot
          (fun node => keptAway (pivot.id + 1) bad node = true))) :=
  if h : (ready.world.handed.all (fun a => keptAway (pivot.id + 1) bad (.obj a)) &&
      (index.idx.toRegion (pivot.id + 1)).toList.all (fun x => !keptAway (pivot.id + 1) bad x) &&
      bad.toList.all (fun y => regions.contains y.addr.region &&
        (index.idx.toNode y).toList.all (fun x => !keptAway (pivot.id + 1) bad x)) &&
      index.idx.groups.all (groupAway (pivot.id + 1) bad) &&
      !regions.contains 0 &&
      (pre ++ crossed).all (fun u => u.unit.id != pivot.id && !regions.contains (u.unit.id + 1) &&
        u.nodes.get.all (keptAway (pivot.id + 1) bad))) = true then by
    simp only [Bool.and_eq_true, Bool.not_eq_true'] at h
    obtain ⟨⟨⟨⟨⟨handed, into⟩, closed⟩, groups⟩, intrinsics⟩, scope⟩ := h
    have tagged : ∀ y ∈ bad.toList, regions.contains y.addr.region = true := fun y hy => by
      have ok := List.all_eq_true.mp closed y hy
      simp only [Bool.and_eq_true] at ok
      exact ok.1
    -- A record with an edge into the region or into `bad` is outside the envelope.
    have outside : ∀ src dst, Edge ready src dst → keptAway (pivot.id + 1) bad dst = false →
        keptAway (pivot.id + 1) bad src = false := by
      intro src dst edge hdst
      rcases index.complete.edge edge with ⟨node, region⟩ | ⟨a, c, rfl, rfl, g, hg, member, ha, hr⟩
      · rcases keptAway_false hdst with hdst | isBad
        · rw [hdst] at region
          have ok := List.all_eq_true.mp into src (Std.HashSet.mem_toList.mpr region)
          simpa using ok
        · have ok := List.all_eq_true.mp closed dst
            (Std.HashSet.mem_toList.mpr (Std.HashSet.mem_iff_contains.mpr isBad))
          simp only [Bool.and_eq_true] at ok
          have ok := List.all_eq_true.mp ok.2 src (Std.HashSet.mem_toList.mpr node)
          simpa using ok
      · have ok := Array.all_eq_true_iff_forall_mem.mp groups g hg
        simp only [groupAway, Bool.or_eq_true, Bool.and_eq_true, Bool.not_eq_true'] at ok
        rcases ok with none | ⟨notR, notBad⟩
        · have ok := List.all_eq_true.mp none _ (Std.HashSet.mem_toList.mpr member)
          simpa using ok
        · exfalso
          rcases keptAway_false hdst with hdst | isBad
          · simp only [HeapNode.addr] at hdst
            rw [hdst] at hr
            rw [Std.HashSet.mem_iff_contains.mp hr] at notR
            cases notR
          · have ok := List.all_eq_true.mp notBad _
              (Std.HashSet.mem_toList.mpr (Std.HashSet.mem_iff_contains.mpr isBad))
            simp only [Bool.not_eq_true'] at ok
            rw [Std.HashSet.mem_iff_contains.mp ha] at ok
            cases ok
    exact some ⟨{
      access := {
        handed := fun a ha => Array.all_eq_true_iff_forall_mem.mp handed a ha
        supplied := fun _ h => by cases h
        closed := fun src dst hsrc edge => by
          cases hdst : keptAway (pivot.id + 1) bad dst with
          | true => rfl
          | false =>
            have hx := outside src dst edge hdst
            exact absurd hsrc (by rw [hx]; decide) }
      away := fun node h => by
        simp only [keptAway, Bool.and_eq_true, bne_iff_ne] at h
        exact h.1
      intrinsic := fun i =>
        keptAway_of_region tagged (show 0 ≠ pivot.id + 1 by omega) intrinsics rfl
      scope := by
        intro u hu
        rw [← List.map_append] at hu
        obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
        have ok := List.all_eq_true.mp scope v hv
        simp only [Bool.and_eq_true, bne_iff_ne, Bool.not_eq_true'] at ok
        obtain ⟨⟨ne, clean⟩, nodes⟩ := ok
        have rne : v.unit.id + 1 ≠ pivot.id + 1 := by omega
        refine ⟨ne, fun a ha => ⟨?_, ?_⟩, fun node hn => ?_⟩
        · exact keptAway_of_region tagged rne clean ha
        · exact keptAway_of_region tagged rne clean ha
        · exact List.all_eq_true.mp nodes node ((v.exactNodes node).mpr hn) }⟩
  else
    none

/-- The envelope from the index: walk back from the pivot's region, stopping
at any record the window holds outright. `none` when the window may reach the
region, or when a check fails. -/
def CheckedIncoming.window? {w} {ready : State w} (index : CheckedIncoming ready)
    (pre crossed : List PreparedUnit) (pivot : LinkedUnit) :
    Option (PLift (∃ A, KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot A)) := do
  let r := pivot.id + 1
  let window := pre ++ crossed
  let K : Std.HashSet Nat := window.foldl (fun k u => k.insert (u.unit.id + 1)) {}
  let handed : Std.HashSet HeapNode := ready.world.handed.foldl (fun s a => s.insert (.obj a)) {}
  let captured : Std.HashSet HeapNode :=
    window.foldl (fun s u => u.nodes.get.foldl (fun s n => s.insert n) s) {}
  let root (node : HeapNode) : Bool :=
    node.addr.region == 0 || K.contains node.addr.region || handed.contains node ||
      captured.contains node
  let seeds := index.idx.groups.foldl (fun acc g =>
    if g.regions.contains r then acc ++ g.members.toArray else acc) (index.idx.toRegion r).toArray
  let bad ← index.idx.backward r root seeds {}
  let regions : Std.HashSet Nat := bad.fold (fun s n => s.insert n.addr.region) {}
  let ⟨checks⟩ ← index.checkAway? pre crossed pivot bad regions
  return ⟨⟨_, checks⟩⟩

/-- The window's envelope: everything outside the pivot's region when no row
points into it, else everything the window can reach. `incoming` finds that
envelope without walking the window's reach; when it fails, the forward walk
names the record that exposes the region. -/
def checkWindow {w} (ready : State w) (incoming : Thunk (Option (CheckedIncoming ready)))
    (pre crossed : List PreparedUnit) (pivot : LinkedUnit) :
    Except StructuralRefusal
      (PLift (∃ A, KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot A)) := do
  match checkPivot ready incoming pre crossed pivot with
  | .ok ⟨checks⟩ => return ⟨⟨_, checks.kept⟩⟩
  | .error (.coded code message) => throw (.coded code message)
  | .error why =>
    if let some index := incoming.get then
      if let some found := index.window? pre crossed pivot then
        return found
    let (K, N) ← (keptEnvelope ready (pre ++ crossed) (pivot.id + 1)).mapError fun node =>
      .unclassified
        s!"the linked state already exposes the region of unit {pivot.id}: the moved window reaches {node.describe}, which points into it"
    let some ⟨checks⟩ := checkKept? ready pre crossed pivot K N | throw why
    return ⟨⟨_, checks⟩⟩

end CoreJS.LinkedBehavior
