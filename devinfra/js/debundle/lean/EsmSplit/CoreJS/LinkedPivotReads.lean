module

public import EsmSplit.CoreJS.KeptPivot

public section

/-! Move an allocating declaration that reads bindings of other units ahead of
crossed code. Its own region gets the usual frame. Each region holding a read
binding gets a second frame, so a crossed unit can neither write that binding
nor allocate into its region. Before the pivot, the region's owner may run: a
local unit only replaces its own region, which keeps pointers into it out of
every other region. These results relate normal completions only; a read in its
TDZ is the caller's concern. -/

namespace CoreJS.LinkedBehavior

/-- Replacing a region keeps every edge from outside it. -/
private theorem Access.put_away {w q A} {s : State w} (access : Access [] A s)
    (away : ∀ node, A node → node.addr.region ≠ q) (H C) :
    Access [] A (s.put q H C) :=
  access.put (R := fun _ => False) ⟨away, fun _ _ h => h.elim⟩ H C

/-- A unit that only replaces its own region. -/
abbrev OwnsRegion (u : LinkedUnit) : Prop :=
  ∀ (w : World) n, ∃ R : Addr → Prop, Local (u.id + 1) R (execStmt n u.env u.stmt : M w Flow)

/-- Local initialization can replace its excluded region without exposing
it to the rest of the envelope. Every other region keeps its rows. -/
theorem localRowsIn {w : World} {id : Nat} {m : M w Flow} {R : Addr → Prop}
    {s t : State w} {f : Flow} {A : HeapNode → Prop} (step : Local (id + 1) R m)
    (access : Access [] A s) (away : ∀ node, A node → node.addr.region ≠ id + 1)
    (run : CoreJS.inRegion id m s = .ok f t) :
    Access [] A t ∧ ∀ q, q ≠ id + 1 → t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]? := by
  obtain ⟨v, hv, rfl⟩ := inRegion_ok_state run
  obtain ⟨H, C, rfl, _⟩ := step _ _ f v (Sees.refl rfl) hv
  refine ⟨Access.withRegion (Access.put_away (Access.withRegion access _) away H C) 0, ?_⟩
  intro q different
  simp [State.put, different.symm]

theorem OwnsRegion.rowsIn {w : World} {n : Nat} {u : LinkedUnit} (owns : OwnsRegion u)
    {s t : State w} {f : Flow} {A : HeapNode → Prop} (access : Access [] A s)
    (away : ∀ node, A node → node.addr.region ≠ u.id + 1)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) :
    Access [] A t ∧ ∀ q, q ≠ u.id + 1 → t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]? := by
  obtain ⟨R, step⟩ := owns w n
  exact localRowsIn step access away run

theorem OwnsRegion.accessIn {w : World} {n : Nat} {u : LinkedUnit} (owns : OwnsRegion u)
    {s t : State w} {f : Flow} {A : HeapNode → Prop} (access : Access [] A s)
    (away : ∀ node, A node → node.addr.region ≠ u.id + 1)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) : Access [] A t :=
  (owns.rowsIn access away run).1

theorem OwnsRegion.access {w : World} {n : Nat} {u : LinkedUnit} (owns : OwnsRegion u)
    {s t : State w} {f : Flow} (access : Access [] (Outside (u.id + 1)) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) : Access [] (Outside (u.id + 1)) t :=
  owns.accessIn access (unprotected_away _ _).region run

/-- An isolated unit frames the whole region `q`, including its fresh allocations. -/
theorem isolatedFrame {w : World} {q : Nat} (hq : q ≠ 0) (n : Nat) {u : LinkedUnit}
    (safe : IsolatedUnit q u) :
    ∃ P : Flow → Prop,
      ReachFrame (fun _ => True) q (fun _ => False) [] (Outside q) P (execStmt n u.env u.stmt : M w Flow) := by
  have frame :=
    (evaluatorFrames w hq (R := fun _ => False) (fun _ _ h => h) n).stmt [] _ u.stmt safe.2
  rw [capture_faithful n u.env u.stmt u.stmt.free (fun _ h => h)] at frame
  exact ⟨_, frame⟩

theorem isolated_access {w : World} {q n : Nat} (hq : q ≠ 0) {u : LinkedUnit}
    (safe : IsolatedUnit q u) {s t : State w} {f : Flow} (access : Access [] (Outside q) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) : Access [] (Outside q) t := by
  obtain ⟨_, frame⟩ := isolatedFrame (w := w) hq n safe
  exact frame.runUnit_access ⟨safe.1, trivial⟩ access run

/-- A successful isolated unit leaves the protected region's existing objects
and cells at exactly the same addresses, and keeps it inaccessible. -/
theorem isolated_rows {w : World} {q n : Nat} (hq : q ≠ 0) {u : LinkedUnit}
    (safe : IsolatedUnit q u) {s t : State w} {f : Flow} (access : Access [] (Outside q) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) :
    Access [] (Outside q) t ∧ t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]? := by
  obtain ⟨_, frame⟩ := isolatedFrame (w := w) hq n safe
  have closed := frame.runUnit_access ⟨safe.1, trivial⟩ access run
  obtain ⟨mid, executed, rfl⟩ := runUnit_ok run
  have kept := frame.preserves { s with region := u.id + 1 } (Access.withRegion access _) ⟨safe.1, trivial⟩
  rw [executed] at kept
  exact ⟨closed, kept.heap, kept.cells⟩

/-- Bindings the initializer reads outside its own region, with the names
as resolved in the pivot's scope. -/
@[expose] def foreignReadBindings : LinkedUnit → List RegionBinding
  | (id, .decl _ _ e, env) =>
    e.readsNow.filterMap fun name => do
      let addr ← env.vars.lookup name
      if addr.region = id + 1 then none else some ⟨name, addr⟩
  | _ => []

@[expose] def foreignReads (pivot : LinkedUnit) : List Addr :=
  (foreignReadBindings pivot).map (·.addr)

theorem mem_foreignReads {id kind name e env z addr}
    (reads : z ∈ e.readsNow) (found : env.vars.lookup z = some addr)
    (foreignRegion : addr.region ≠ id + 1) :
    addr ∈ foreignReads (id, .decl kind name e, env) := by
  apply List.mem_map.mpr
  exact ⟨⟨z, addr⟩, List.mem_filterMap.mpr ⟨z, reads, by
    simp [found, foreignRegion]⟩, rfl⟩

abbrev ReadsLocal (u : LinkedUnit) : Prop :=
  ∀ (w : World) n,
    Local (u.id + 1) (· ∈ foreignReads u) (execStmt n u.env u.stmt : M w Flow)

/-- An allocation-only declaration of a binding in its own region sees that
region and the bindings it reads. -/
def readingLocal? (u : LinkedUnit) : Option (PLift (ReadsLocal u)) :=
  if h : ownedAllocDecl u then
    some ⟨by
      obtain ⟨id, stmt, env⟩ := u
      cases stmt <;> simp only [ownedAllocDecl, Bool.and_eq_true, Bool.false_eq_true] at h
      case decl kind name e =>
        intro w n
        refine decl_local h.1 n env kind name ?_ (fun _ found => inRegion_owns h.2 found)
        intro z hz c found
        by_cases own : c.region = id + 1
        · exact Or.inr own
        · exact Or.inl (mem_foreignReads hz found own)⟩
  else none

theorem readingLocal?_isSome_iff (u : LinkedUnit) :
    (readingLocal? u).isSome = true ↔ ownedAllocDecl u = true := by
  by_cases h : ownedAllocDecl u = true <;> simp [readingLocal?, h]

def ownsRegion? (u : LinkedUnit) : Option (PLift (OwnsRegion u)) :=
  if h : localPivotOk u = true then
    some ⟨fun _ n => ⟨_, localPivotOk_sound h n⟩⟩
  else
    (readingLocal? u).map fun ⟨l⟩ => ⟨fun w n => ⟨_, l w n⟩⟩

/-- A unit that runs before the pivot leaves the read region `q` alone, or owns it. -/
@[expose] def PrefixUnit (q : Nat) (u : LinkedUnit) : Prop :=
  IsolatedUnit q u ∨ (u.id + 1 = q ∧ OwnsRegion u)

/-- The frame checks for one region holding a binding the pivot reads. -/
structure CheckedRegion {w : World} (ready : State w) (pre crossed : List LinkedUnit) (q : Nat) :
    Prop where
  nonzero : q ≠ 0
  access : Access [] (Outside q) ready
  pre : ∀ u ∈ pre, PrefixUnit q u
  crossed : ∀ u ∈ crossed, IsolatedUnit q u

structure CheckedReads {w : World} (ready : State w) (pre crossed : List LinkedUnit)
    (pivot : LinkedUnit) (reads : List Addr) (A : HeapNode → Prop) : Prop where
  pivot : KeptPivot ready pre crossed pivot A
  regions : ∀ a ∈ reads, CheckedRegion ready pre crossed a.region

theorem CheckedReads.forWorld {ready : State World.probe} {pre crossed pivot reads A}
    (checks : CheckedReads ready pre crossed pivot reads A) (w : World) (display : Display) :
    CheckedReads (linkState w display ready) pre crossed pivot reads A :=
  ⟨checks.pivot.forWorld w display, fun a ha =>
    let region := checks.regions a ha
    ⟨region.nonzero, Access.linkState region.access, region.pre, region.crossed⟩⟩

/-- Combine the pivot region's frame with one whole-region frame per read binding. -/
private theorem Res.Preserves.withReads {α} {W : World} {result : Res W α} {r : Nat}
    {s : State W} {reads : List Addr} (own : result.Preserves r (fun _ => False) s)
    (regions : ∀ a ∈ reads, result.Preserves a.region (fun _ => False) s) :
    result.Preserves r (· ∈ reads) s := by
  cases result with
  | fuel => trivial
  | violated _ => trivial
  | ok _ t =>
    exact ⟨own.heap, own.cells, fun c hc => by
      unfold State.cellAt; rw [(regions c hc).cells], own.region, own.live, own.sealedProps,
      own.rootOwnAbsent, own.writable, own.regions⟩
  | throw _ t =>
    exact ⟨own.heap, own.cells, fun c hc => by
      unfold State.cellAt; rw [(regions c hc).cells], own.region, own.live, own.sealedProps,
      own.rootOwnAbsent, own.writable, own.regions⟩
  | unknown _ t =>
    exact ⟨own.heap, own.cells, fun c hc => by
      unfold State.cellAt; rw [(regions c hc).cells], own.region, own.live, own.sealedProps,
      own.rootOwnAbsent, own.writable, own.regions⟩

/-- The invariant the reading-pivot proof carries: the window's envelope is
closed, and no pointer leads into any read region. -/
@[expose] def ReadsAccess {W : World} (reads : List Addr) (A : HeapNode → Prop) (s : State W) : Prop :=
  Access [] A s ∧ ∀ a ∈ reads, Access [] (Outside a.region) s

theorem CheckedReads.keep {W : World} {ready : State W} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop}
    (checks : CheckedReads ready pre crossed pivot reads A)
    (n : Nat) : ∀ u ∈ crossed, ∀ (t t' : State W) (f : Flow), ReadsAccess reads A t →
      unitStep n u t = .ok f t' → ReadsAccess reads A t' := by
  intro u hu t t' f ht run
  refine ⟨(checks.pivot.step (List.mem_append_right _ hu) ht.1 run).1, fun a ha => ?_⟩
  let region := checks.regions a ha
  exact isolated_access region.nonzero (region.crossed u hu) (ht.2 a ha) run

theorem CheckedReads.prefix {W : World} {ready : State W} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop}
    (checks : CheckedReads ready pre crossed pivot reads A)
    (n : Nat) : ∀ t, runUnits n pre ready = .ok () t → ReadsAccess reads A t := by
  have prefixKeep :
      ∀ us : List LinkedUnit, (∀ u ∈ us, u ∈ pre) →
        ∀ (s t : State W), ReadsAccess reads A s → runUnits n us s = .ok () t →
          ReadsAccess reads A t := by
    intro us
    induction us with
    | nil =>
      intro _ s t hs run
      cases run
      exact hs
    | cons u us ih =>
      intro inPre s t hs run
      obtain ⟨flow, mid, step, tail⟩ := bind_ok run
      have hu := inPre u List.mem_cons_self
      refine ih (fun v hv => inPre v (List.mem_cons_of_mem _ hv)) mid t ?_ tail
      refine ⟨(checks.pivot.step (List.mem_append_left _ hu) hs.1 step).1, fun a ha => ?_⟩
      let region := checks.regions a ha
      rcases region.pre u hu with isolated | ⟨owner, owns⟩
      · exact isolated_access region.nonzero isolated (hs.2 a ha) step
      · have before := hs.2 a ha
        rw [← owner] at before ⊢
        exact owns.access before step
  exact fun t run =>
    prefixKeep pre (fun _ h => h) ready t
      ⟨checks.pivot.access, fun a ha => (checks.regions a ha).access⟩ run

/-- A crossed unit leaves the pivot's region and the read bindings as they are. -/
theorem CheckedReads.frame {W : World} {ready : State W} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop}
    (checks : CheckedReads ready pre crossed pivot reads A)
    (n : Nat) {u : LinkedUnit} (hu : u ∈ crossed) (s : State W) (hs : ReadsAccess reads A s) :
    FramesAt (pivot.id + 1) (· ∈ reads) (execStmt n u.env u.stmt) { s with region := u.id + 1 } := by
  have hw := List.mem_append_right pre hu
  have frameR := checks.pivot.frame n hw
  have accessR := Access.withRegion hs.1 (u.id + 1)
  refine ⟨fun H C => frameR.replace _ H C accessR (checks.pivot.runs hw), ?_⟩
  apply Res.Preserves.withReads (frameR.preserves _ accessR (checks.pivot.runs hw))
  intro a ha
  let region := checks.regions a ha
  obtain ⟨_, frameQ⟩ := isolatedFrame (w := W) region.nonzero n (region.crossed u hu)
  exact frameQ.preserves _ (Access.withRegion (hs.2 a ha) _) ⟨(region.crossed u hu).1, trivial⟩

/-- Semantic window facts for a pivot that reads foreign cells. The invariant
can protect individual cells without excluding every object in the same region. -/
structure ReadWindow {W : World} (ready : State W) (pre crossed : List LinkedUnit)
    (pivot : LinkedUnit) (reads : List Addr) (A : HeapNode → Prop) (P : State W → Prop) : Prop where
  kept : KeptPivot ready pre crossed pivot A
  access : ∀ s, P s → Access [] A s
  start : ∀ n t, runUnits n pre ready = .ok () t → P t
  keep : ∀ n u, u ∈ crossed → ∀ t t' f, P t → unitStep n u t = .ok f t' → P t'
  frame : ∀ n u, u ∈ crossed → ∀ s, P s →
    FramesAt (pivot.id + 1) (· ∈ reads) (execStmt n u.env u.stmt) { s with region := u.id + 1 }

theorem CheckedReads.window {W : World} {ready : State W} {pre crossed pivot reads A}
    (checks : CheckedReads ready pre crossed pivot reads A) :
    ReadWindow ready pre crossed pivot reads A (ReadsAccess reads A) :=
  ⟨checks.pivot, fun _ h => h.1, checks.prefix, checks.keep, fun n _ hu => checks.frame n hu⟩

theorem checkedReads_move {W : World} {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop} {P : State W → Prop} (n : Nat) (final : State W)
    (localStep : Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M W Flow))
    (checks : ReadWindow ready pre crossed pivot reads A P) :
    runUnits n (pre ++ crossed ++ [pivot] ++ suffix) ready = .ok () final ↔
      runUnits n (pre ++ [pivot] ++ crossed ++ suffix) ready = .ok () final := by
  have hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot) :=
    fun u hu => ⟨local_frame_units_commuteOn localStep (checks.frame n u hu),
      frame_local_units_commuteOn localStep (checks.frame n u hu)⟩
  exact (runUnits_pivot n pre crossed suffix pivot _ ready final (checks.start n) (checks.keep n)
    hcomm).symm

/-- Check one region holding a read binding, naming the obligation that fails. -/
private def checkRegion {w : World} (ready : State w)
    (incoming : Thunk (Option (IncomingRegions ready))) (pre crossed : List PreparedUnit)
    (pivot : Nat) (read : RegionBinding) :
    Except StructuralRefusal
      (PLift (CheckedRegion ready (pre.map (·.unit)) (crossed.map (·.unit)) read.addr.region)) :=
  do
  let q := read.addr.region
  let owner := q - 1
  let binding := s!"the binding of unit {owner} that unit {pivot} reads"
  let subject := ProtectedRegion.readBinding pivot read
  let refuse (position : MovedRegionAccessPosition) (found : Option PreparedUnit)
      (message : Nat → String) :=
    let reason := message ((found.map (·.unit.id)).getD owner)
    match found with
    | some u =>
      match unitRegionAccess? q u with
      | some access => StructuralRefusal.region ⟨subject, .windowScope ⟨u.unit.id, position⟩ access⟩ reason
      | none => StructuralRefusal.coded .movedRegionAccess reason
    | none => StructuralRefusal.coded .movedRegionAccess reason
  unless (crossed.all (unitEnvOk q)) do
    throw (refuse .wouldBeCrossed (crossed.find? (fun u => !(unitEnvOk q u)))
      (fun id => s!"crossed unit {id} may write {binding}"))
  let preOk (u : PreparedUnit) :=
    unitEnvOk q u || (u.unit.id + 1 == q && (ownsRegion? u.unit).isSome)
  unless pre.all preOk do
    throw (refuse .alreadyEvaluated (pre.find? (fun u => !(preOk u)))
      (fun id => s!"unit {id} may let crossed code write {binding}"))
  let some ⟨hq⟩ := (if h : q ≠ 0 then some (PLift.up h) else none) |
    throw (.region ⟨subject, .readOutsideUnits⟩ s!"unit {pivot} reads a binding outside every unit")
  if let some ⟨access⟩ := outsideAccess? ready incoming q then
    if crossedOk : crossed.all (unitEnvOk q) = true then
      if prefixOk : pre.all preOk = true then
        return ⟨hq, access, by
          intro u hu
          obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
          have ok := List.all_eq_true.mp prefixOk v hv
          simp only [preOk, Bool.or_eq_true, Bool.and_eq_true, beq_iff_eq] at ok
          rcases ok with isolated | ⟨owner, owns⟩
          · exact Or.inl
              (isolatedUnits_of_check (r := q) (units := [v]) (by simp [isolated]) v.unit (by simp))
          · exact Or.inr ⟨owner, ((ownsRegion? v.unit).get owns).down⟩,
          isolatedUnits_of_check crossedOk⟩
  throw (.region ⟨subject, .linkedState (linkedRegionExposure? ready q)⟩
    s!"the linked state may let crossed code write {binding}")

def checkRegions {w : World} (ready : State w) (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed : List PreparedUnit) (pivot : Nat) :
    (reads : List RegionBinding) →
      Except StructuralRefusal
        (PLift (∀ a ∈ reads.map RegionBinding.addr,
          CheckedRegion ready (pre.map (·.unit)) (crossed.map (·.unit)) a.region))
  | [] => return ⟨by simp⟩
  | a :: rest => do
    let ⟨head⟩ ← checkRegion ready incoming pre crossed pivot a
    let ⟨tail⟩ ← checkRegions ready incoming pre crossed pivot rest
    return ⟨by
      intro b hb
      rcases List.mem_cons.mp hb with rfl | hb
      · exact head
      · exact tail b hb⟩

/-- The frame checks for a pivot that reads bindings in other regions. -/
def checkReads {w : World} (ready : State w) (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed : List PreparedUnit)
    (pivot : LinkedUnit) :
    Except StructuralRefusal
      (PLift (∃ A, CheckedReads ready (pre.map (·.unit)) (crossed.map (·.unit))
        pivot (foreignReads pivot) A)) :=
  do
  let ⟨own⟩ ← checkWindow ready incoming pre crossed pivot
  let ⟨regions⟩ ← checkRegions ready incoming pre crossed pivot.id (foreignReadBindings pivot)
  return ⟨by obtain ⟨A, own⟩ := own; exact ⟨A, own, regions⟩⟩

end CoreJS.LinkedBehavior
