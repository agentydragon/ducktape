import EsmSplit.CoreJS.ThrowPivot

/-! Move an allocating pivot ahead of units that cannot reach the rows
observing its region. The units that run before the pivot has crossed stay in
an envelope `A` that excludes the pivot's region; rows outside `A`, such as
the hoisted functions of a module that evaluates later, may point into it. -/

namespace CoreJS.LinkedBehavior

variable {W : World}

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

/-- **Unreachable observers, uncaught exceptions.** A pivot that completes from
every state between units ends with the same uncaught exceptions in both orders. -/
theorem keptPivot_throw {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {A : HeapNode → Prop} (n : Nat) (localStep : PivotLocal W n pivot)
    (checks : KeptPivot ready pre crossed pivot A) (region0 : ready.region = 0)
    (completes : ∀ t : State W, PivotReady ready pivot [] t →
      ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u)
    (v : Val) (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    ThrowsAt n (pre ++ crossed ++ [pivot] ++ suffix) ready v out world view ↔
      ThrowsAt n (pre ++ [pivot] ++ crossed ++ suffix) ready v out world view := by
  let P : State W → Prop := fun s => Access [] A s ∧ PivotReady ready pivot [] s
  have hprefix : ∀ t, runUnits n pre ready = .ok () t → P t := by
    intro t run
    obtain ⟨access, heap, cells, region⟩ :=
      KeptPivot.prefix checks pre (fun u hu => List.mem_append_left _ hu) ready t checks.access run
    exact ⟨access, region region0, heap, cells, fun _ h => by simp at h⟩
  have hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t' := by
    intro u hu t t' f ht run
    obtain ⟨access, heap, cells, region⟩ := checks.step (List.mem_append_right _ hu) ht.1 run
    obtain ⟨_, heap0, cells0, _⟩ := ht.2
    exact ⟨access, region, heap.trans heap0, cells.trans cells0, fun _ h => by simp at h⟩
  have framesAt : ∀ u ∈ crossed, ∀ t, P t →
      FramesAt (pivot.id + 1) (fun _ => False) (execStmt n u.env u.stmt)
        { t with region := u.id + 1 } := by
    intro u hu t ht
    have hw := List.mem_append_right pre hu
    have frame := checks.frame n hw
    exact ⟨fun H C => frame.replace _ H C (Access.withRegion ht.1 _) (checks.runs hw),
      frame.preserves _ (Access.withRegion ht.1 _) (checks.runs hw)⟩
  have hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot) :=
    fun u hu => ⟨local_frame_units_commuteOn localStep (framesAt u hu),
      frame_local_units_commuteOn localStep (framesAt u hu)⟩
  have completes' : ∀ t, P t → ∃ f H C, unitStep n pivot t = .ok f (t.put (pivot.id + 1) H C) := by
    intro t ht
    obtain ⟨f, u, hu⟩ := completes t ht.2
    obtain ⟨H, C, rfl, _⟩ := localStep _ _ f u (Sees.refl rfl) hu
    refine ⟨f, H, C, ?_⟩
    rw [← put_region ht.2.1]
    exact runUnit_of hu
  have replace : ∀ u ∈ crossed, ∀ t, P t → ∀ H C,
      unitStep n u (t.put (pivot.id + 1) H C) = (unitStep n u t).put (pivot.id + 1) H C :=
    fun u hu t ht H C => FramesAt.runUnit_replace (framesAt u hu t ht) H C
  have hidden : ∀ t, P t → ∀ v t', runUnits n crossed t = .throw v t' → ∀ H C,
      View (t'.put (pivot.id + 1) H C) v = View t' v := by
    intro t ht v t' run H C
    obtain ⟨access, safe⟩ :=
      KeptPivot.throw checks crossed (fun u hu => List.mem_append_right _ hu) t t' v ht.1 run
    exact view_put access safe checks.away H C
  exact runUnits_pivot_throw n (pivot.id + 1) pre crossed suffix pivot P ready hprefix hkeep hcomm
    completes' replace hidden v out world view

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
          · exact List.all_eq_true.mp nodes node (by rw [v.exactNodes]; exact hn) }⟩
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

end CoreJS.LinkedBehavior
