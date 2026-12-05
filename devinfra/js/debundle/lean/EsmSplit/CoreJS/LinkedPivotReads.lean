import EsmSplit.CoreJS.HiddenRegion
import EsmSplit.CoreJS.LinkWorld

/-! Move an allocating declaration that reads bindings of other units ahead of
crossed code. Its own region gets the usual frame. Each region holding a read
binding gets a second frame, so a crossed unit can neither write that binding
nor allocate into its region. Before the pivot, the region's owner may run: a
local unit only replaces its own region, which keeps pointers into it out of
every other region. These results relate normal completions only; a read in its
TDZ is the caller's concern. -/

namespace CoreJS.LinkedBehavior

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

/-- Replacing a region keeps every edge from outside it. -/
private theorem Access.put_outside {w q} {s : State w} (access : Access [] (Outside q) s) (H C) :
    Access [] (Outside q) (s.put q H C) := by
  refine ⟨access.handed, access.supplied, ?_⟩
  intro src dst hsrc edge
  cases edge with
  | obj ho hm =>
    rename_i a o
    have hr : a.region ≠ q := hsrc
    rw [State.objAt_put, ite_eq_right hr] at ho
    exact access.closed _ _ hsrc (.obj ho hm)
  | cell hc hm =>
    rename_i a b
    have hr : a.region ≠ q := hsrc.1
    rw [State.cellAt_put, ite_eq_right hr] at hc
    exact access.closed _ _ hsrc (.cell hc hm)

/-- A unit that only replaces its own region. -/
abbrev OwnsRegion (u : LinkedUnit) : Prop :=
  ∀ (w : World) n, ∃ R : Addr → Prop, Local (u.id + 1) R (execStmt n u.env u.stmt : M w Flow)

/-- The locality lemma: a successful owner keeps other regions' pointers out of its region. -/
theorem OwnsRegion.access {w : World} {n : Nat} {u : LinkedUnit} (owns : OwnsRegion u)
    {s t : State w} {f : Flow} (access : Access [] (Outside (u.id + 1)) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) : Access [] (Outside (u.id + 1)) t := by
  obtain ⟨v, hv, rfl⟩ := runUnit_ok run
  obtain ⟨R, localStep⟩ := owns w n
  obtain ⟨H, C, rfl, _⟩ := localStep _ _ f v (Sees.refl rfl) hv
  exact Access.withRegion (Access.put_outside (Access.withRegion access _) H C) 0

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

/-- Bindings the initializer reads outside its own region. -/
def foreignReads : LinkedUnit → List Addr
  | (id, .decl _ _ e, env) =>
    (e.readsNow.filterMap fun z => env.vars.lookup z).filter (·.region != id + 1)
  | _ => []

abbrev ReadsLocal (u : LinkedUnit) : Prop :=
  ∀ (w : World) n,
    Local (u.id + 1) (· ∈ foreignReads u) (execStmt n u.env u.stmt : M w Flow)

/-- An allocation-only declaration of a binding in its own region sees that
region and the bindings it reads. -/
def readingLocal? : (u : LinkedUnit) → Option (PLift (ReadsLocal u))
  | (id, .decl kind name e, env) =>
    if h : e.allocOnly = true ∧ inRegion (id + 1) env name = true then
      some ⟨by
        intro w n
        refine decl_local h.1 n env kind name ?_ (fun _ found => inRegion_owns h.2 found)
        intro z hz c found
        by_cases own : c.region = id + 1
        · exact Or.inr own
        · refine Or.inl ?_
          simp only [foreignReads, List.mem_filter, List.mem_filterMap, bne_iff_ne, ne_eq]
          exact ⟨⟨z, hz, found⟩, own⟩⟩
    else none
  | _ => none

def ownsRegion? (u : LinkedUnit) : Option (PLift (OwnsRegion u)) :=
  if h : localPivotOk u = true then
    some ⟨fun _ n => ⟨_, localPivotOk_sound h n⟩⟩
  else
    (readingLocal? u).map fun ⟨l⟩ => ⟨fun w n => ⟨_, l w n⟩⟩

/-- A unit that runs before the pivot leaves the read region `q` alone, or owns it. -/
def PrefixUnit (q : Nat) (u : LinkedUnit) : Prop :=
  IsolatedUnit q u ∨ (u.id + 1 = q ∧ OwnsRegion u)

/-- The frame checks for one region holding a binding the pivot reads. -/
structure CheckedRegion {w : World} (ready : State w) (pre crossed : List LinkedUnit) (q : Nat) :
    Prop where
  nonzero : q ≠ 0
  access : Access [] (Outside q) ready
  pre : ∀ u ∈ pre, PrefixUnit q u
  crossed : ∀ u ∈ crossed, IsolatedUnit q u

structure CheckedReads {w : World} (ready : State w) (pre crossed : List LinkedUnit)
    (pivot : LinkedUnit) (reads : List Addr) : Prop where
  pivot : CheckedPivot ready pre crossed pivot
  regions : ∀ a ∈ reads, CheckedRegion ready pre crossed a.region

theorem CheckedReads.forWorld {ready : State World.probe} {pre crossed pivot reads}
    (checks : CheckedReads ready pre crossed pivot reads) (w : World) (display : Display) :
    CheckedReads (linkState w display ready) pre crossed pivot reads :=
  ⟨⟨Access.linkState checks.pivot.access, checks.pivot.scope⟩, fun a ha =>
    let region := checks.regions a ha
    ⟨region.nonzero, Access.linkState region.access, region.pre, region.crossed⟩⟩

/-- Combine the pivot region's frame with one whole-region frame per read binding. -/
private theorem Res.Preserves.withReads {α} {W : World} {result : Res W α} {r : Nat}
    {s : State W} {reads : List Addr} (own : result.Preserves r (fun _ => False) s)
    (regions : ∀ a ∈ reads, result.Preserves a.region (fun _ => False) s) :
    result.Preserves r (· ∈ reads) s := by
  cases result with
  | fuel => trivial
  | ok _ t =>
    exact ⟨own.heap, own.cells, fun c hc => by
      unfold State.cellAt; rw [(regions c hc).cells], own.region⟩
  | throw _ t =>
    exact ⟨own.heap, own.cells, fun c hc => by
      unfold State.cellAt; rw [(regions c hc).cells], own.region⟩
  | unknown _ t =>
    exact ⟨own.heap, own.cells, fun c hc => by
      unfold State.cellAt; rw [(regions c hc).cells], own.region⟩

/-- The invariant the reading-pivot proof carries: no pointer into the pivot's
region or into any read region. -/
def ReadsAccess {W : World} (pivot : LinkedUnit) (reads : List Addr) (s : State W) : Prop :=
  Access [] (Outside (pivot.id + 1)) s ∧ ∀ a ∈ reads, Access [] (Outside a.region) s

theorem CheckedReads.keep {W : World} {ready : State W} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} (checks : CheckedReads ready pre crossed pivot reads)
    (n : Nat) : ∀ u ∈ crossed, ∀ (t t' : State W) (f : Flow), ReadsAccess pivot reads t →
      unitStep n u t = .ok f t' → ReadsAccess pivot reads t' := by
  have hr : pivot.id + 1 ≠ 0 := by omega
  intro u hu t t' f ht run
  refine
    ⟨isolated_access hr (checks.pivot.scope u (List.mem_append_right _ hu)) ht.1 run,
      fun a ha => ?_⟩
  let region := checks.regions a ha
  exact isolated_access region.nonzero (region.crossed u hu) (ht.2 a ha) run

theorem CheckedReads.prefix {W : World} {ready : State W} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} (checks : CheckedReads ready pre crossed pivot reads)
    (n : Nat) : ∀ t, runUnits n pre ready = .ok () t → ReadsAccess pivot reads t := by
  have hr : pivot.id + 1 ≠ 0 := by omega
  have prefixKeep :
      ∀ us : List LinkedUnit, (∀ u ∈ us, u ∈ pre) →
        ∀ (s t : State W), ReadsAccess pivot reads s → runUnits n us s = .ok () t →
          ReadsAccess pivot reads t := by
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
      refine
        ⟨isolated_access hr (checks.pivot.scope u (List.mem_append_left _ hu)) hs.1 step,
          fun a ha => ?_⟩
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
    {pivot : LinkedUnit} {reads : List Addr} (checks : CheckedReads ready pre crossed pivot reads)
    (n : Nat) {u : LinkedUnit} (hu : u ∈ crossed) (s : State W) (hs : ReadsAccess pivot reads s) :
    FramesAt (pivot.id + 1) (· ∈ reads) (execStmt n u.env u.stmt) { s with region := u.id + 1 } := by
  have hr : pivot.id + 1 ≠ 0 := by omega
  have own := checks.pivot.scope u (List.mem_append_right _ hu)
  obtain ⟨_, frameR⟩ := isolatedFrame (w := W) hr n own
  have accessR := Access.withRegion hs.1 (u.id + 1)
  refine ⟨fun H C => frameR.replace _ H C accessR ⟨own.1, trivial⟩, ?_⟩
  apply Res.Preserves.withReads (frameR.preserves _ accessR ⟨own.1, trivial⟩)
  intro a ha
  let region := checks.regions a ha
  obtain ⟨_, frameQ⟩ := isolatedFrame (w := W) region.nonzero n (region.crossed u hu)
  exact frameQ.preserves _ (Access.withRegion (hs.2 a ha) _) ⟨(region.crossed u hu).1, trivial⟩

theorem checkedReads_move {W : World} {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} (n : Nat) (final : State W)
    (localStep : Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M W Flow))
    (checks : CheckedReads ready pre crossed pivot reads) :
    runUnits n (pre ++ crossed ++ [pivot] ++ suffix) ready = .ok () final ↔
      runUnits n (pre ++ [pivot] ++ crossed ++ suffix) ready = .ok () final := by
  have hcomm :
      ∀ u ∈ crossed,
        CommuteOn (ReadsAccess pivot reads) (unitStep n pivot) (unitStep n u) ∧
          CommuteOn (ReadsAccess pivot reads) (unitStep n u) (unitStep n pivot) :=
    fun u hu => ⟨local_frame_units_commuteOn localStep (checks.frame n hu),
      frame_local_units_commuteOn localStep (checks.frame n hu)⟩
  exact (runUnits_pivot n pre crossed suffix pivot _ ready final (checks.prefix n) (checks.keep n)
    hcomm).symm

/-- Check one region holding a read binding, naming the obligation that fails. -/
private def checkRegion {w : World} (ready : State w) (pre crossed : List PreparedUnit)
    (pivot q : Nat) :
    Except StructuralRefusal
      (PLift (CheckedRegion ready (pre.map (·.unit)) (crossed.map (·.unit)) q)) :=
  do
  let owner := q - 1
  let binding := s!"the binding of unit {owner} that unit {pivot} reads"
  unless (crossed.all (unitEnvOk q)) do
    let offender := (crossed.find? (fun u => !(unitEnvOk q u))).map (·.unit.id)
    throw (.coded .movedRegionAccess
      s!"crossed unit {offender.getD owner} may write {binding}")
  let preOk (u : PreparedUnit) :=
    unitEnvOk q u || (u.unit.id + 1 == q && (ownsRegion? u.unit).isSome)
  unless pre.all preOk do
    let offender := (pre.find? (fun u => !(preOk u))).map (·.unit.id)
    throw (.coded .movedRegionAccess
      s!"unit {offender.getD owner} may let crossed code write {binding}")
  let some ⟨hq⟩ := (if h : q ≠ 0 then some (PLift.up h) else none) |
    throw (.unclassified s!"unit {pivot} reads a binding outside every unit")
  if access : accessOk ready [] (outsideRegion q) = true then
    if crossedOk : crossed.all (unitEnvOk q) = true then
      if prefixOk : pre.all preOk = true then
        return ⟨hq, accessOk_outsideRegion access, by
          intro u hu
          obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
          have ok := List.all_eq_true.mp prefixOk v hv
          simp only [preOk, Bool.or_eq_true, Bool.and_eq_true, beq_iff_eq] at ok
          rcases ok with isolated | ⟨owner, owns⟩
          · exact Or.inl
              (isolatedUnits_of_check (units := [v]) (by simp [isolated]) v.unit (by simp))
          · exact Or.inr ⟨owner, ((ownsRegion? v.unit).get owns).down⟩,
          isolatedUnits_of_check crossedOk⟩
  throw (.unclassified
    s!"the linked state may let crossed code write {binding}")

def checkRegions {w : World} (ready : State w) (pre crossed : List PreparedUnit) (pivot : Nat) :
    (reads : List Addr) →
      Except StructuralRefusal
        (PLift (∀ a ∈ reads, CheckedRegion ready (pre.map (·.unit)) (crossed.map (·.unit)) a.region))
  | [] => return ⟨by simp⟩
  | a :: rest => do
    let ⟨head⟩ ← checkRegion ready pre crossed pivot a.region
    let ⟨tail⟩ ← checkRegions ready pre crossed pivot rest
    return ⟨by
      intro b hb
      rcases List.mem_cons.mp hb with rfl | hb
      · exact head
      · exact tail b hb⟩

/-- The frame checks for a pivot that reads bindings in other regions. -/
def checkReads {w : World} (ready : State w) (pre crossed : List PreparedUnit)
    (pivot : LinkedUnit) (reads : List Addr) :
    Except StructuralRefusal
      (PLift (CheckedReads ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot reads)) :=
  do
  let ⟨own⟩ ← checkPivot ready pre crossed pivot
  let ⟨regions⟩ ← checkRegions ready pre crossed pivot.id reads
  return ⟨own, regions⟩

end CoreJS.LinkedBehavior
