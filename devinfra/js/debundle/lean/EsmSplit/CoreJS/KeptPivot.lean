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

/-! The shared abrupt-exit induction: a window preserves the envelope for
throwing or stopping results, and thrown values remain inside it. -/
private theorem KeptPivot.stepAccessible {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} {u : LinkedUnit}
    (hu : u ∈ pre ++ crossed) {s : State W} (access : Access [] A s) :
    Res.Accessible (unitStep n u s) [] A (fun _ => True) := by
  have hp := (checks.frame n hu).accessible _ (Access.withRegion access (u.id + 1))
    (checks.runs hu)
  simp only [unitStep, runUnit, inRegion_result]
  cases h : execStmt n u.env u.stmt { s with region := u.id + 1 } with
  | ok f t =>
    simp only [h, Res.Accessible]
    exact ⟨trivial, Access.withRegion hp.2 0⟩
  | throw v t =>
    simp only [h, Res.Accessible] at hp ⊢
    exact hp
  | unknown why t =>
    simp only [h, Res.Accessible] at hp ⊢
    exact hp
  | fuel =>
    simp only [h, Res.Accessible] at hp ⊢
    trivial
  | violated promise =>
    simp only [h, Res.Accessible] at hp ⊢
    trivial

private theorem KeptPivot.abrupt {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} :
    ∀ (us : List LinkedUnit), (∀ u ∈ us, u ∈ pre ++ crossed) →
      ∀ (s : State W) (result : Res W Unit), Access [] A s → runUnits n us s = result →
        Res.Accessible result [] A (fun _ => True)
  | [], _, _, result, access, run => by
    cases run
    exact ⟨trivial, access⟩
  | u :: us, mem, s, result, access, run => by
    have hu := mem u List.mem_cons_self
    rw [runUnits_cons_apply] at run
    cases h : unitStep n u s with
    | ok f t1 =>
      rw [h] at run
      exact KeptPivot.abrupt checks us (fun x hx => mem x (List.mem_cons_of_mem _ hx)) t1 result
        (checks.step hu access h).1 run
    | throw v' t' =>
      rw [h] at run
      cases run
      exact checks.stepAccessible hu access
    | unknown why' t' =>
      rw [h] at run
      cases run
      exact checks.stepAccessible hu access
    | fuel => rw [h] at run; cases run
    | violated _ => rw [h] at run; cases run

/-- Window units that throw keep the envelope and throw a value inside it. -/
theorem KeptPivot.throw {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} :
    ∀ us : List LinkedUnit, (∀ u ∈ us, u ∈ pre ++ crossed) → ∀ (s t : State W) (v : Val),
      Access [] A s → runUnits n us s = .throw v t → Access [] A t ∧ SafeVal A v := by
  intro us mem s t v access run
  have h := checks.abrupt us mem s (.throw v t) access run
  exact ⟨h.2, h.1⟩

/-- Window units that stop keep the envelope. -/
theorem KeptPivot.stop {ready : State W} {pre crossed pivot A}
    (checks : KeptPivot ready pre crossed pivot A) {n : Nat} :
    ∀ us : List LinkedUnit, (∀ u ∈ us, u ∈ pre ++ crossed) → ∀ (s t : State W) (why : UnknownReason),
      Access [] A s → runUnits n us s = .unknown why t → Access [] A t := by
  intro us mem s t why access run
  exact checks.abrupt us mem s (.unknown why t) access run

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

/-- A record by kind and the unit owning its region; region 0 holds the promises. -/
def _root_.CoreJS.HeapNode.describe : HeapNode → String
  | .obj a => s!"object {a.index} of {if a.region == 0 then "the promises" else s!"unit {a.region - 1}"}"
  | .cell a => s!"binding {a.index} of {if a.region == 0 then "the promises" else s!"unit {a.region - 1}"}"

/-- The envelope for the window's regions, regions that cannot reach the pivot,
and the individual records found by traversal. The pivot's
region `r` is never admitted; the intrinsic region 0 always is. -/
def keptAllowed (r : Nat) (K : Std.HashSet Nat) (N : Std.HashSet HeapNode) (safeRegion : Nat → Bool)
    (node : HeapNode) : Bool :=
  node.addr.region != r && (node.addr.region == 0 || K.contains node.addr.region ||
    safeRegion node.addr.region || N.contains node)

/-- Check a proposed envelope. The proposal is untrusted: closure is checked
on every record of `ready`, and each window unit's region and captures against it. -/
def checkKept? {w} (ready : State w) (pre crossed : List PreparedUnit) (pivot : LinkedUnit)
    (K : Std.HashSet Nat) (N : Std.HashSet HeapNode) (safeRegion : Nat → Bool) :
    Option
      (PLift
        (KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot
          (fun node => keptAllowed (pivot.id + 1) K N safeRegion node = true))) := do
  let allowed := keptAllowed (pivot.id + 1) K N safeRegion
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

private structure EnvelopeVisit where
  root : RegionPathRoot
  node : HeapNode
  stepsRev : List HeapNode := []

private def EnvelopeVisit.atRoot (root : RegionPathRoot) : EnvelopeVisit :=
  { root, node := root.node }

private def EnvelopeVisit.follow (visit : EnvelopeVisit) (node : HeapNode) : EnvelopeVisit :=
  { visit with node, stepsRev := node :: visit.stepsRev }

/-- Depth-first closure. An edge into region `r` stops it with the path from
the window's root. The pending visits share previously traversed path tails. -/
private partial def closeFrom {w} (ready : State w) (r : Nat) (safeRegion : Nat → Bool) (stack : Array EnvelopeVisit)
    (seen : Std.HashSet HeapNode) : Except EnvelopeVisit (Std.HashSet HeapNode) :=
  match stack.back? with
  | none => .ok seen
  | some visit =>
    let stack := stack.pop
    if safeRegion visit.node.addr.region || seen.contains visit.node then
      closeFrom ready r safeRegion stack seen
    else
      let targets := edgesOf ready visit.node
      match targets.find? (·.addr.region == r) with
      | some target => .error (visit.follow target)
      | none => closeFrom ready r safeRegion (stack ++ targets.toArray.map visit.follow) (seen.insert visit.node)

/-- Propose the envelope for a window: its units' regions whole, plus every
record reachable from them, their captures, the handed objects and the
promises. Fails with a concrete path into region `r`. -/
def keptEnvelope {w} (ready : State w) (pre crossed : List PreparedUnit) (r : Nat) (safeRegion : Nat → Bool) :
    Except RegionAccessPath (Std.HashSet Nat × Std.HashSet HeapNode) := do
  let window := pre.map (fun u => (u, RegionWindowUnit.mk u.unit.id .alreadyEvaluated)) ++
    crossed.map (fun u => (u, RegionWindowUnit.mk u.unit.id .wouldBeCrossed))
  let K : Std.HashSet Nat := window.foldl (fun k (u, _) => k.insert (u.unit.id + 1)) {}
  let owners : Std.HashMap Nat (PreparedUnit × RegionWindowUnit) :=
    window.foldl (fun owners entry => owners.insert (entry.1.unit.id + 1) entry) {}
  let mut stack := (rowNodes ready 0).map (EnvelopeVisit.atRoot ∘ .linkedRecord)
  for q in K.toList do
    if let some (_, owner) := owners[q]? then
      stack := stack ++ (rowNodes ready q).map (EnvelopeVisit.atRoot ∘ .unitRegion owner)
  for a in ready.world.handed do
    stack := stack.push (EnvelopeVisit.atRoot (.handedObject a))
  for (u, accessor) in window do
    stack := stack ++ u.nodes.get.toArray.map
      (fun node => EnvelopeVisit.atRoot (.unitCapture accessor node none))
  let path (visit : EnvelopeVisit) : RegionAccessPath :=
    let root := match visit.root with
      | .unitCapture accessor node _ =>
        let capture := owners[accessor.id + 1]?.bind (fun (u, _) => u.unit.captureOf? node)
        .unitCapture accessor node capture
      | root => root
    regionAccessPath ready root visit.stepsRev.reverse
  if let some visit := stack.find? (·.node.addr.region == r) then
    throw (path visit)
  let N ← (closeFrom ready r safeRegion stack {}).mapError path
  return (K, N)

private partial def closeIncoming (incoming : Std.HashMap Nat (Std.HashSet Nat))
    (stack : List Nat) (seen : Std.HashSet Nat) : Std.HashSet Nat :=
  match stack with
  | [] => seen
  | q :: rest =>
    if seen.contains q then closeIncoming incoming rest seen
    else closeIncoming incoming ((incoming.getD q {}).toList ++ rest) (seen.insert q)

/-- Region predecessors of `r`, including `r` itself. Check proposals against
the linked heap before using their complement as an evaluation envelope. -/
def incomingRegionClosure (incoming : Std.HashMap Nat (Std.HashSet Nat)) (r : Nat) : Std.HashSet Nat :=
  closeIncoming incoming [r] {}

/-- Excluding the incoming closure of the pivot gives a forward-closed envelope.
The coarser region graph is tried first; the record-level envelope can still
succeed when the region check loses precision. -/
private def checkRegionEnvelope? {w} (ready : State w) (index : IncomingRegions ready)
    (pre crossed : List PreparedUnit) (pivot : LinkedUnit) (blocked : Std.HashSet Nat) :
    Option (PLift (∃ A, KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot A)) := do
  let allowed (node : HeapNode) := !blocked.contains node.addr.region
  if pivotBlocked : blocked.contains (pivot.id + 1) = true then
    if promises : blocked.contains 0 = false then
      if handed : ready.world.handed.all (fun a => allowed (.obj a)) = true then
        if scope : (pre ++ crossed).all (fun u =>
            !blocked.contains (u.unit.id + 1) && u.nodes.get.all allowed) = true then
          if closed : blocked.toList.all (fun q => (index.incoming.getD q {}).toList.all
              blocked.contains) = true then
            return ⟨⟨fun node => allowed node = true, {
              access := ⟨Array.all_eq_true_iff_forall_mem.mp handed, by simp, by
                intro src dst srcOk edge
                cases mark : blocked.contains dst.addr.region with
                | false => simp [allowed, mark]
                | true =>
                  have dstMem : dst.addr.region ∈ blocked.toList := Std.HashSet.mem_toList.mpr mark
                  have pred := List.all_eq_true.mp closed _ dstMem
                  have srcMark := List.all_eq_true.mp pred _ (Std.HashSet.mem_toList.mpr (index.complete edge))
                  simp [allowed, srcMark] at srcOk⟩
              away := fun node good eq => by simp [allowed, eq, pivotBlocked] at good
              intrinsic := fun i => by simp [allowed, HeapNode.addr, promises]
              scope := by
                intro u hu
                rw [← List.map_append] at hu
                obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
                have ok := List.all_eq_true.mp scope v hv
                simp only [Bool.and_eq_true, Bool.not_eq_true'] at ok
                refine ⟨fun eq => ?_, fun a ha => ⟨?_, ?_⟩, fun node hn => ?_⟩
                · have eq' : blocked.contains (v.unit.id + 1) = true := by rw [eq]; exact pivotBlocked
                  rw [eq'] at ok
                  simp at ok
                · simp [allowed, HeapNode.addr, ha, ok.1]
                · simp [allowed, HeapNode.addr, ha, ok.1]
                · exact List.all_eq_true.mp ok.2 node ((v.exactNodes node).mpr hn) }⟩⟩
  none

/-- The window's envelope: everything outside the pivot's region when no row
points into it, else everything the window can reach. -/
def checkWindow {w} (ready : State w) (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed : List PreparedUnit) (pivot : LinkedUnit) :
    Except StructuralRefusal
      (PLift (∃ A, KeptPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot A)) := do
  let indexed := incoming.get.map fun index => (index, incomingRegionClosure index.incoming (pivot.id + 1))
  if let some (index, blocked) := indexed then
    if let some checks := checkRegionEnvelope? ready index pre crossed pivot blocked then
      return checks
  match checkPivot ready incoming pre crossed pivot with
  | .ok ⟨checks⟩ => return ⟨⟨_, checks.kept⟩⟩
  | .error why =>
    if why.reasonCode.isSome then throw why
    -- Every record path into the pivot projects to a path in the incoming region graph.
    -- Skipping the complement preserves the first failing DFS path; checkKept? still
    -- verifies closure of the enlarged envelope on success. Without an index, skip nothing.
    let safeRegion := fun q => indexed.any fun (_, blocked) => !blocked.contains q
    let (K, N) ← (keptEnvelope ready pre crossed (pivot.id + 1) safeRegion).mapError fun path =>
      let exposure := if path.steps.isEmpty then
          s!"{path.root.node.describe} inside it"
        else
          let node := (path.steps.dropLast.getLast?.map RegionPathStep.node).getD path.root.node
          s!"{node.describe}, which points into it"
      .region ⟨movedRegionSubject pivot, .linkedState (some path)⟩
        s!"the linked state already exposes the region of unit {pivot.id}: the moved window reaches {exposure}"
    let some ⟨checks⟩ := checkKept? ready pre crossed pivot K N safeRegion |
      throw (.region ⟨movedRegionSubject pivot, .linkedState (linkedRegionExposure? ready (pivot.id + 1))⟩
        why.reason)
    return ⟨⟨_, checks⟩⟩

end CoreJS.LinkedBehavior
