import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.HiddenRegion
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.LinkedPivotInit
import EsmSplit.CoreJS.PrefixProjection
import EsmSplit.CoreJS.StateMatch
import EsmSplit.CoreJS.StructuralRefusal
import EsmSplit.CoreJS.ThrowPivot

namespace CoreJS.LinkedBehavior

theorem checkedPivot_move {W : World} {ready : State W} {pre crossed suffix} {pivot : LinkedUnit}
    (n : Nat) (final : State W) (localStep : PivotLocal W n pivot)
    (checks : CheckedPivot ready pre crossed pivot) :
    runUnits n (pre ++ crossed ++ [pivot] ++ suffix) ready = .ok () final ↔
      runUnits n (pre ++ [pivot] ++ crossed ++ suffix) ready = .ok () final := by
  refine runUnits_pivot_normal (G := fun _ => True) n final (fun _ => False) _ checks.access localStep ?_
  intro u hu
  obtain ⟨away, scope⟩ := checks.scope u hu
  refine ⟨fun eq => away (congrArg (· + 1) eq), trivial, [], by simp, ?_⟩
  rw [← capture_faithful n u.env u.stmt u.stmt.free (fun _ h => h)]
  have frames :=
    evaluatorFrames W (r := pivot.id + 1) (by omega) (R := fun _ => False) (fun _ _ h => h) n
  have step := frames.stmt [] (u.env.capture u.stmt.free) u.stmt scope
  refine ⟨step.replace, step.preserves, ?_⟩
  intro s access away
  have result := step.accessible s access away
  cases h : execStmt n (u.env.capture u.stmt.free) u.stmt s <;> rw [h] at result
  case ok v t => exact ⟨trivial, result.2⟩
  all_goals exact result

/-- A successful frame check and a local pivot preserve successful final states across the move. -/
theorem pivotFrameOk_move {W : World} {ready : State W} {pre crossed : List PreparedUnit}
    {suffix : List LinkedUnit} {pivot : LinkedUnit} (n : Nat) (final : State W)
    (localStep : PivotLocal W n pivot) (ok : pivotFrameOk ready pre crossed pivot = true) :
    runUnits n (pre.map (·.unit) ++ crossed.map (·.unit) ++ [pivot] ++ suffix) ready =
        .ok () final ↔
      runUnits n (pre.map (·.unit) ++ [pivot] ++ crossed.map (·.unit) ++ suffix) ready =
        .ok () final :=
  checkedPivot_move n final localStep (pivotFrameOk_sound ok)

private theorem CheckedPivot.forWorld {ready pre crossed pivot}
    (checks : CheckedPivot ready pre crossed pivot) (w : World) (display : Display) :
    CheckedPivot (linkState w display ready) pre crossed pivot :=
  ⟨Access.linkState checks.access, checks.scope⟩

private abbrev original (units : List PreparedUnit) :=
  units.map PreparedUnit.unit

private structure CheckedSchedule (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (source : List PreparedUnit) where
  units : List LinkedUnit
  moves : Nat
  equivalent : RunsAgree intrinsics ready (source.map (·.unit)) units

private abbrev MoveEquivalent (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre crossed : List PreparedUnit) (pivot : PreparedUnit) :=
  ∀ suffix : List LinkedUnit,
    RunsAgree intrinsics ready (original pre ++ original crossed ++ [pivot.unit] ++ suffix)
      (original pre ++ [pivot.unit] ++ original crossed ++ suffix)

/-- A checked local pivot that completes agrees on every outcome. -/
private theorem pivotAgree {intrinsics : List StableIntrinsic} {ready : State World.probe}
    {pre crossed suffix : List LinkedUnit} {pivot : LinkedUnit}
    (localStep : PivotLocalFor intrinsics pivot) (checks : CheckedPivot ready pre crossed pivot)
    (region0 : ready.region = 0) (done : completionChecked intrinsics ready [] pivot = true) :
    RunsAgree intrinsics ready (pre ++ crossed ++ [pivot] ++ suffix)
      (pre ++ [pivot] ++ crossed ++ suffix) := by
  obtain ⟨bound, completes⟩ := completionChecked_sound done
  refine ⟨fun w hw display n final => checkedPivot_move n final (localStep w hw n) (checks.forWorld w display),
    bound, fun w hw display n hn v out world view => ?_⟩
  exact checkedReads_throw n (Local.of_false (localStep w hw n))
    ⟨checks.forWorld w display, fun _ h => by simp at h⟩
    region0 (fun _ _ _ h => by simp at h) (fun t ht => completes w hw display n hn t ht) v out world view

/-- A checked reading pivot that completes agrees on every outcome. -/
private theorem readsAgree {intrinsics : List StableIntrinsic} {ready : State World.probe}
    {pre crossed suffix : List LinkedUnit} {pivot : LinkedUnit} (reads : ReadsLocal pivot)
    (checks : CheckedReads ready pre crossed pivot (foreignReads pivot))
    (init : CheckedInit ready pre pivot) (region0 : ready.region = 0)
    (done : completionChecked intrinsics ready (foreignReads pivot) pivot = true) :
    RunsAgree intrinsics ready (pre ++ crossed ++ [pivot] ++ suffix)
      (pre ++ [pivot] ++ crossed ++ suffix) := by
  obtain ⟨bound, completes⟩ := completionChecked_sound done
  refine ⟨fun w _ display n final => checkedReads_move n final (reads w n) (checks.forWorld w display),
    bound, fun w hw display n hn v out world view => ?_⟩
  exact checkedReads_throw n (reads w n) (checks.forWorld w display) region0
    (CheckedInit.initialized (checks.forWorld w display) (init.forWorld w display) n)
    (fun t ht => completes w hw display n hn t ht) v out world view

/-- An inert pivot leaves every reset state as it is. -/
private theorem inertAgree {intrinsics : List StableIntrinsic} {ready : State World.probe}
    {pre crossed suffix : List LinkedUnit} {pivot : LinkedUnit} (inert : pivot.stmt.inert = true)
    (region0 : ready.region = 0) :
    RunsAgree intrinsics ready (pre ++ crossed ++ [pivot] ++ suffix)
      (pre ++ [pivot] ++ crossed ++ suffix) := by
  refine ⟨fun w hw display n final => ?_, 1, fun w hw display n hn v out world view => ?_⟩
  · apply Iff.symm
    apply
      runUnits_pivot n _ _ _ pivot (fun _ => True) _ _ (fun _ _ => trivial)
        (fun _ _ _ _ _ _ _ => trivial)
    intro u _
    exact ⟨fun s _ => inert_commute inert s, fun s _ => commute_inert inert s⟩
  · have idle := fun (t : State w) (ht : t.region = 0) => inert_idle inert hn t ht
    have e1 := runUnits_idle idle (pre ++ crossed) suffix (linkState w display ready) region0
    have e2 := runUnits_idle idle pre (crossed ++ suffix) (linkState w display ready) region0
    simp only [List.append_assoc] at e1 e2 ⊢
    simp only [ThrowsAt, e1, e2]

/-- Peel observer rows in order, proving isolation in the current heap before
recursing. Restore each entire row before the arbitrary suffix runs. -/
private def checkMaskedMove? (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre crossed : List PreparedUnit) (pivot : PreparedUnit)
    (localStep : PivotLocalFor intrinsics pivot.unit) :
    List Nat → Option (PLift (MoveEquivalent intrinsics ready pre crossed pivot))
  | [] => do
    let ⟨checks⟩ ← (checkPivot ready pre crossed pivot.unit).toOption
    let ⟨region0⟩ ← if h : ready.region = 0 then some (PLift.up h) else none
    let ⟨done⟩ ←
      if h : completionChecked intrinsics ready [] pivot.unit = true then some (PLift.up h) else none
    return ⟨fun _ => pivotAgree localStep checks region0 done⟩
  | q :: rest => do
    let masked := ready.put q #[] #[]
    let ⟨hq, access, scope⟩ ← checkIsolated? masked q (pre ++ crossed ++ [pivot])
    let ⟨inner⟩ ← checkMaskedMove? intrinsics masked pre crossed pivot localStep rest
    return ⟨by
        simp only [List.map_append, List.map_cons, List.map_nil] at scope
        let H := ready.heap[q]?.getD #[]
        let C := ready.cells[q]?.getD #[]
        have restore (w : World) (display : Display) : (linkState w display masked).put q H C = linkState w display ready := by
          change linkState w display ((ready.put q #[] #[]).put q H C) = _
          rw [State.put_put]
          simp only [State.put, H, C, set!_same rfl]
        have reordered :
          ∀ u ∈ original pre ++ [pivot.unit] ++ original crossed, IsolatedUnit q u := by
          intro u hu
          apply scope
          simpa only [List.mem_append, List.mem_singleton, or_assoc, or_left_comm, or_comm] using hu
        have ok : ∀ (suffix : List LinkedUnit) w, StableIntrinsic.Worlds intrinsics w →
            ∀ display n (final : State w),
              runUnits n (original pre ++ original crossed ++ [pivot.unit] ++ suffix)
                  (linkState w display ready) = .ok () final ↔
                runUnits n (original pre ++ [pivot.unit] ++ original crossed ++ suffix)
                  (linkState w display ready) = .ok () final := by
          intro suffix w hw display n final
          rw [← restore w display, runUnits_restore hq n _ suffix scope _ _ (Access.linkState access) H C,
            runUnits_restore hq n _ suffix reordered _ _ (Access.linkState access) H C]
          apply exists_congr
          intro t
          apply and_congr_left
          intro _
          simpa only [List.append_nil] using (inner []).1 w hw display n t
        intro suffix
        obtain ⟨bound, thrown⟩ := (inner []).2
        refine ⟨ok suffix, bound, fun w hw display n hn v out world view => ?_⟩
        apply throwsAt_append_congr (fun t => by simpa only [List.append_nil] using ok [] w hw display n t)
        intro v out world view
        rw [← restore w display, throwsAt_put_isolated hq scope (Access.linkState access) H C,
          throwsAt_put_isolated hq reordered (Access.linkState access) H C]
        simpa only [List.append_nil] using thrown w hw display n hn v out world view⟩

/-- The rows outside region `r` with a direct edge into it, and whether the
world was handed an object there. Diagnostics only. -/
private def exposingRowsOf {α} (kind : String) (rows : Array (Array α)) (edges : α → List HeapNode)
    (r : Nat) : List String :=
  rows.zipIdx.toList.filterMap fun (row, q) =>
    if q != r && row.any (fun o => (edges o).any (·.addr.region == r)) then
      some (if q == 0 then s!"{kind} row 0 (link time)" else s!"{kind} row {q} (unit {q - 1})")
    else none

private def exposingRows {w} (s : State w) (r : Nat) : List String :=
  (if s.world.handed.any (·.region == r) then ["a handed object"] else []) ++
    exposingRowsOf "object" s.heap Obj.nodes r ++ exposingRowsOf "cell" s.cells Binding.nodes r

private def listSome (items : List String) : String :=
  let shown := ", ".intercalate (items.take 8)
  if items.length > 8 then s!"{shown} and {items.length - 8} more" else shown

/-- Replay `checkMaskedMove?`'s isolation steps and name the first one that
fails. Diagnostics only: the move was already refused. -/
private def maskingOutcome {w} (s : State w) (pre crossed : List PreparedUnit) (pivot : PreparedUnit) :
    List Nat → String
  | [] =>
    let r := pivot.unit.id + 1
    if accessOk s [] (outsideRegion r) then
      match (pre ++ crossed).find? (fun u => !(unitEnvOk r u)) with
      | some u => s!"after masking, unit {u.unit.id} has access to the moved region"
      | none => "masking clears the frame, but the move is still not proven"
    else
      s!"after masking, still exposed by {listSome (exposingRows s r)}"
  | q :: rest =>
    if q == 0 then
      "row 0 holds link-time objects and cannot be masked"
    else
      let masked := s.put q #[] #[]
      if !accessOk masked [] (outsideRegion q) then
        s!"region {q} is itself exposed by {listSome (exposingRows masked q)}"
      else
        match (pre ++ crossed ++ [pivot]).find? (fun u => !(unitEnvOk q u)) with
        | some u => s!"unit {u.unit.id} has access to observer region {q}"
        | none => maskingOutcome masked pre crossed pivot rest

/-- Add to an "already exposes" refusal the rows that expose the region and
why masking them failed. -/
private def explainExposure {w} (ready : State w) (pre crossed : List PreparedUnit)
    (pivot : PreparedUnit) (masks : Bool) (why : StructuralRefusal) : StructuralRefusal :=
  let r := pivot.unit.id + 1
  if accessOk ready [] (outsideRegion r) then why
  else
    let qs := observerRegions ready r
    let direct :=
      if qs.isEmpty then "no object row to mask"
      else s!"masking object rows {qs}: {maskingOutcome ready pre crossed pivot qs}"
    let closure :=
      match observerClosure ready r with
      | .error stop => stop.describe
      | .ok outer =>
        if outer == qs then "the observer closure adds no rows"
        else s!"masking the observer closure {outer.take 8}: {maskingOutcome ready pre crossed pivot outer}"
    let tried := if masks then "" else "a pivot that reads other bindings is not masked; if it were, "
    why.mapReason (· ++ s!"; exposed by {listSome (exposingRows ready r)}; {tried}{direct}; {closure}")

/-- Instantiation has already initialized hoisted functions in both links. For an
inert body step, even a crossed unit that calls the function commutes with it.
An allocating initializer still needs the region and capture checks. -/
private def checkMove (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre crossed suffix : List PreparedUnit) (pivot : PreparedUnit) :
    Except StructuralRefusal
      (PLift
        (RunsAgree intrinsics ready ((pre ++ crossed ++ [pivot] ++ suffix).map (·.unit))
          ((pre ++ [pivot] ++ crossed ++ suffix).map (·.unit)))) :=
  do
  let some ⟨region0⟩ := (if h : ready.region = 0 then some (PLift.up h) else none) |
    throw (.unclassified "the linked state does not start between units")
  if inert : pivot.unit.stmt.inert = true then
    return ⟨by
        simpa only [List.map_append, List.map_cons, List.map_nil] using
          inertAgree (suffix := original suffix) inert region0⟩
  let notCompleted :=
    StructuralRefusal.unclassified
      s!"unit {pivot.unit.id} may not complete ahead of crossed units: its initializer is outside the fragment proven to complete, or it may use a binding before its initialization"
  let some ⟨localStep⟩ := checkedLocal? intrinsics pivot.unit |
    match readingLocal? pivot.unit with
    | some ⟨reads⟩ => do
      unless readyPivot pivot.unit do
        throw (.unclassified
          s!"unit {pivot.unit.id} reads bindings in an initializer that may throw ahead of crossed units")
      let tdz := StructuralRefusal.unclassified
        s!"unit {pivot.unit.id} may read a binding before its initialization (TDZ)"
      unless (foreignReads pivot.unit).all (cellReady ready (pre.map (·.unit))) do
        throw tdz
      unless keysReady ready (pre.map (·.unit)) pivot.unit do
        throw (.unclassified
          s!"unit {pivot.unit.id} reads a computed key that may not hold a primitive")
      let some ⟨init⟩ := checkInit? ready pre pivot.unit | throw tdz
      let ⟨checks⟩ ←
        (checkReads ready pre crossed pivot.unit (foreignReads pivot.unit)).mapError
          (explainExposure ready pre crossed pivot false)
      let some ⟨done⟩ :=
        (if h : completionChecked intrinsics ready (foreignReads pivot.unit) pivot.unit = true then
          some (PLift.up h) else none) | throw notCompleted
      return ⟨by
          simpa only [List.map_append, List.map_cons, List.map_nil] using
            readsAgree (suffix := original suffix) reads checks init region0 done⟩
    | none =>
      throw
        (.coded .nonLocalAllocation s!"unit {pivot.unit.id} is not a local allocating declaration")
  unless completionChecked intrinsics ready [] pivot.unit do
    throw notCompleted
  match checkPivot ready pre crossed pivot.unit with
  | .ok ⟨checks⟩ =>
    let some ⟨done⟩ :=
      (if h : completionChecked intrinsics ready [] pivot.unit = true then some (PLift.up h)
        else none) | throw notCompleted
    return ⟨by
        simpa only [List.map_append, List.map_cons, List.map_nil] using
          pivotAgree (suffix := original suffix) localStep checks region0 done⟩
  | .error why =>
    let qs := observerRegions ready (pivot.unit.id + 1)
    if qs.isEmpty then
      throw (explainExposure ready pre crossed pivot true why)
    let masked := checkMaskedMove? intrinsics ready pre crossed pivot localStep
    let some ⟨move⟩ :=
      masked qs <|>
        (do
          let outer ← observerClosure? ready (pivot.unit.id + 1)
          guard (outer != qs)
          masked outer) | throw (explainExposure ready pre crossed pivot true why)
    return ⟨by
        simpa only [original, List.map_append, List.map_cons, List.map_nil] using
          move (original suffix)⟩

/-- Move an ordered run across the same crossed code one declaration at a time.
Each check sees the prefix produced by the previous one. -/
private def checkRun? (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre crossed suffix : List PreparedUnit) :
    (group : List PreparedUnit) →
      Option
        (PLift
          (RunsAgree intrinsics ready (original (pre ++ crossed ++ group ++ suffix))
            (original (pre ++ group ++ crossed ++ suffix))))
  | [] => some ⟨by simpa using RunsAgree.refl intrinsics ready (original (pre ++ crossed ++ suffix))⟩
  | a :: rest => do
    let ⟨first⟩ ← (checkMove intrinsics ready pre crossed (rest ++ suffix) a).toOption
    let ⟨tail⟩ ← checkRun? intrinsics ready (pre ++ [a]) crossed suffix rest
    return ⟨by
        simp only [original, List.map_append, List.map_cons, List.map_nil, List.append_assoc,
          List.cons_append, List.nil_append] at first tail ⊢
        exact first.trans tail⟩

/-- Rotate a local initializer across other local steps in distinct regions;
their stored captures may mention each other. -/
private theorem rotateLocal (n : Nat) (s final : State w) (pre group suffix : List LinkedUnit)
    (b : LinkedUnit) (hb : PivotLocal w n b)
    (locals : ∀ a ∈ group, b.id ≠ a.id ∧ PivotLocal w n a) :
    runUnits n (pre ++ [b] ++ group ++ suffix) s = .ok () final ↔
      runUnits n (pre ++ group ++ [b] ++ suffix) s = .ok () final := by
  apply
    runUnits_pivot n pre group suffix b (fun _ => True) _ _ (fun _ _ => trivial)
      (fun _ _ _ _ _ _ _ => trivial)
  intro a ha
  obtain ⟨diff, localA⟩ := locals a ha
  exact
    ⟨fun t _ => local_units_commute diff hb localA nofun nofun t, fun t _ =>
      local_units_commute diff.symm localA hb nofun nofun t⟩

/-- The binding rows of `u`'s own region are as in `ready`. -/
private abbrev OwnCells {w : World} (ready : State World.probe) (u : LinkedUnit) (s : State w) :
    Prop :=
  ∀ c, c.region = u.id + 1 → s.cellAt c = (linkState w [] ready).cellAt c

/-- A unit that cannot throw from a state keeping its own binding rows: a quiet
statement, or a checked `var` declaration, whose binding is writable as linked. -/
private def rowQuiet (ready : State World.probe) (u : LinkedUnit) : Bool :=
  u.stmt.quietAhead || varPivot ready u

private theorem rowQuiet_noThrow {ready : State World.probe} {u : LinkedUnit}
    (h : rowQuiet ready u = true) {w : World} (n : Nat) {s : State w}
    (own : u.stmt.quietAhead = false → OwnCells ready u s) : (unitStep n u s).NoThrow := by
  cases hq : u.stmt.quietAhead
  · simp only [rowQuiet, hq, Bool.false_or] at h
    exact varPivot_noThrow (ready := linkState w [] ready) h n (own hq)
  · exact runUnit_noThrow (quietAhead_noThrow hq n u.env _)

/-- Local units in distinct regions keep each other's binding rows, so a run of
row-quiet units that starts with those rows as linked does not throw. -/
private theorem runUnits_noThrow_own {ready : State World.probe} {w : World} {n : Nat} :
    ∀ (us : List LinkedUnit), (us.map (·.id)).Nodup → (∀ u ∈ us, PivotLocal w n u) →
      (∀ u ∈ us, rowQuiet ready u = true) → ∀ s : State w,
      (∀ u ∈ us, u.stmt.quietAhead = false → OwnCells ready u s) → (runUnits n us s).NoThrow
  | [], _, _, _, _, _ => trivial
  | u :: us, nodup, locals, quiet, s, own => by
    rw [runUnits_cons_apply]
    have hu := rowQuiet_noThrow (quiet u List.mem_cons_self) n (own u List.mem_cons_self)
    cases h : unitStep n u s with
    | ok f t =>
      simp only [List.map_cons, List.nodup_cons] at nodup
      refine runUnits_noThrow_own us nodup.2 (fun v hv => locals v (List.mem_cons_of_mem _ hv))
        (fun v hv => quiet v (List.mem_cons_of_mem _ hv)) t (fun v hv nq c hc => ?_)
      have diff : v.id ≠ u.id := fun eq => nodup.1 (eq ▸ List.mem_map_of_mem hv)
      obtain ⟨x, hx, rfl⟩ := runUnit_ok h
      obtain ⟨H, C, rfl, _⟩ := locals u List.mem_cons_self _ _ f x (Sees.refl rfl) hx
      have other : c.region ≠ u.id + 1 := by omega
      rw [← own v (List.mem_cons_of_mem _ hv) nq c hc]
      change ({ s with region := u.id + 1 }.put (u.id + 1) H C).cellAt c = s.cellAt c
      rw [State.cellAt_put, if_neg other]
      rfl
    | throw => rw [h] at hu; exact hu.elim
    | unknown | fuel => trivial

/-- Local units rotate on every outcome when each is row-quiet and the run
before them keeps the binding rows of the `var` declarations among them. -/
private theorem rotateAgree {intrinsics : List StableIntrinsic} {ready : State World.probe}
    (pre group suffix : List LinkedUnit) (b : LinkedUnit) (hb : PivotLocalFor intrinsics b)
    (locals : ∀ w, StableIntrinsic.Worlds intrinsics w → ∀ n,
      ∀ a ∈ group, b.id ≠ a.id ∧ PivotLocal w n a)
    (nodup : ((b :: group).map (·.id)).Nodup) (quiet : ∀ u ∈ b :: group, rowQuiet ready u = true)
    (rows : ∀ u ∈ b :: group, u.stmt.quietAhead = false → ∀ w display n t,
      runUnits n pre (linkState w display ready) = .ok () t → OwnCells ready u t) :
    RunsAgree intrinsics ready (pre ++ [b] ++ group ++ suffix) (pre ++ group ++ [b] ++ suffix) := by
  refine ⟨fun w hw display n final => rotateLocal n _ final pre group suffix b (hb w hw n)
    (locals w hw n), 0, fun w hw display n _ v out world view => ?_⟩
  have perm : ∀ u, u ∈ group ++ [b] ↔ u ∈ b :: group := fun u => by simp [or_comm]
  have allLocal : ∀ u ∈ b :: group, PivotLocal w n u := by
    intro u hu
    rcases List.mem_cons.mp hu with rfl | hu
    · exact hb w hw n
    · exact (locals w hw n u hu).2
  have nodup' : ((group ++ [b]).map (·.id)).Nodup :=
    ((List.perm_append_singleton b group).map (·.id)).nodup_iff.mpr nodup
  have ok : ∀ (s t : State w), runUnits n ([b] ++ group) s = .ok () t ↔
      runUnits n (group ++ [b]) s = .ok () t := by
    intro s t
    simpa using rotateLocal n s t [] group [] b (hb w hw n) (locals w hw n)
  simpa only [List.append_assoc] using
    throwsAt_quiet_segment (pre := pre) (a := [b] ++ group) (suffix := suffix) (linkState w display ready)
      (fun t ht => runUnits_noThrow_own (b :: group) nodup allLocal quiet t
        fun u hu nq => rows u hu nq w display n t ht)
      (fun t ht => runUnits_noThrow_own _ nodup' (fun u hu => allLocal u ((perm u).1 hu))
        (fun u hu => quiet u ((perm u).1 hu)) t
        fun u hu nq => rows u ((perm u).1 hu) nq w display n t ht)
      ok v out world view

/-- Every prefix of `before` keeps the binding rows of `u`'s region, once the
observer rows `qs` are masked in order. Each masked row is restored after the
prefix; the prefix is isolated from it, so it reads nothing there. -/
private def checkOwnRows? (u : LinkedUnit) (before : List PreparedUnit) :
    (s : State World.probe) → List Nat →
      Option (PLift (∀ pre, pre <+: original before → ∀ w display n t,
        runUnits n pre (linkState w display s) = .ok () t → OwnCells s u t))
  | s, [] => do
    let ⟨hz, access, scope⟩ ← checkIsolated? s (u.id + 1) before
    return ⟨fun pre hpre w display n t run c hc =>
      prefix_cells hz pre (fun x hx => scope x (hpre.subset hx)) _ t (Access.linkState access) run
        c hc⟩
  | s, o :: rest => do
    let masked := s.put o #[] #[]
    let ⟨other⟩ ← if h : o ≠ u.id + 1 then some (PLift.up h) else none
    let ⟨ho, access, scope⟩ ← checkIsolated? masked o before
    let ⟨inner⟩ ← checkOwnRows? u before masked rest
    return ⟨by
      intro pre hpre w display n t run c hc
      let H := s.heap[o]?.getD #[]
      let C := s.cells[o]?.getD #[]
      have restore : (linkState w display masked).put o H C = linkState w display s := by
        change linkState w display ((s.put o #[] #[]).put o H C) = _
        rw [State.put_put]
        simp only [State.put, H, C, set!_same rfl]
      have away : c.region ≠ o := fun eq => other (eq ▸ hc)
      rw [← restore] at run
      have split := (runUnits_restore ho n pre [] (fun x hx => scope x (hpre.subset hx))
        (linkState w display masked) t (Access.linkState access) H C).mp (by simpa using run)
      obtain ⟨t', run', last⟩ := split
      cases last
      rw [State.cellAt_put, if_neg away, inner pre hpre w display n t' run' c hc]
      change (s.put o #[] #[]).cellAt c = s.cellAt c
      rw [State.cellAt_put, if_neg away]⟩

/-- The units before a rotation, and every prefix of them, keep the binding
rows of each rotated `var` declaration. Observer rows into such a region are
masked as for a move. -/
private def checkRows? (ready : State World.probe) (before : List PreparedUnit) :
    (us : List PreparedUnit) →
      Option (PLift (∀ u ∈ us.map (·.unit), u.stmt.quietAhead = false →
        ∀ pre, pre <+: original before → ∀ w display n t,
          runUnits n pre (linkState w display ready) = .ok () t → OwnCells ready u t))
  | [] => some ⟨by simp⟩
  | u :: us => do
    let ⟨tail⟩ ← checkRows? ready before us
    if hq : u.unit.stmt.quietAhead = true then
      return ⟨by
        intro v hv nq
        rcases List.mem_cons.mp hv with rfl | hv
        · rw [hq] at nq; contradiction
        · exact tail v hv nq⟩
    else
      let q := u.unit.id + 1
      let ⟨own⟩ ←
        checkOwnRows? u.unit before ready [] <|>
          checkOwnRows? u.unit before ready (observerRegions ready q) <|>
          (do checkOwnRows? u.unit before ready (← observerClosure? ready q))
      return ⟨by
        intro v hv nq
        rcases List.mem_cons.mp hv with rfl | hv
        · exact own
        · exact tail v hv nq⟩

/-- For crossed code X, a local group G and its later initializer b, prove
X G b ≃ X b G ≃ b X G ≃ b G X ≃ G b X. Only the two rotations use
local commutation; every crossing of X uses the regular linked move check. -/
private def checkGroup? (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre crossed group suffix : List PreparedUnit) (b : PreparedUnit) :
    Option
      (PLift
        (RunsAgree intrinsics ready (original (pre ++ crossed ++ group ++ [b] ++ suffix))
          (original (pre ++ group ++ [b] ++ crossed ++ suffix)))) :=
  do
  let ⟨hb⟩ ← checkedLocal? intrinsics b.unit
  -- Each rotation exchanges units that cannot throw from the states between them.
  if quiet : (b :: group).all (rowQuiet ready ·.unit) then
    if nodup : ((b :: group).map (·.unit.id)).Nodup then
      if checked : group.all (fun a => (checkedLocal? intrinsics a.unit).isSome) then
        let ⟨rows⟩ ← checkRows? ready (pre ++ crossed) (b :: group)
        let ⟨moveB⟩ ← (checkMove intrinsics ready pre crossed (group ++ suffix) b).toOption
        let ⟨moveGroup⟩ ← checkRun? intrinsics ready (pre ++ [b]) crossed suffix group
        have ids : ((b.unit :: original group).map (·.id)).Nodup := by
          simpa only [original, List.map_cons, List.map_map, Function.comp_def] using nodup
        have locals : ∀ w, StableIntrinsic.Worlds intrinsics w → ∀ n,
            ∀ a ∈ original group, b.unit.id ≠ a.id ∧ PivotLocal w n a := by
          intro w hw n a ha
          obtain ⟨u, hu, rfl⟩ := List.mem_map.mp ha
          have ok := List.all_eq_true.mp checked u hu
          refine ⟨fun eq => ?_, ((checkedLocal? intrinsics u.unit).get ok).down w hw n⟩
          simp only [List.map_cons, List.nodup_cons] at ids
          exact ids.1 (eq ▸ List.mem_map_of_mem ha)
        have quietUnits : ∀ u ∈ b.unit :: original group, rowQuiet ready u = true := by
          intro u hu
          have all := List.all_eq_true.mp quiet
          rcases List.mem_cons.mp hu with rfl | hu
          · exact all b List.mem_cons_self
          · obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
            exact all v (List.mem_cons_of_mem _ hv)
        have rowsAt : ∀ pre', pre' <+: original (pre ++ crossed) →
            ∀ u ∈ b.unit :: original group, u.stmt.quietAhead = false → ∀ w display n t,
              runUnits n pre' (linkState w display ready) = .ok () t → OwnCells ready u t :=
          fun pre' hpre u hu nq => rows u (by simpa only [original, List.map_cons] using hu) nq
            pre' hpre
        return ⟨by
            have before := rotateAgree (ready := ready) (original pre ++ original crossed)
              (original group) (original suffix) b.unit hb locals ids quietUnits
              (rowsAt _ (by simp [original]))
            have after := rotateAgree (ready := ready) (original pre) (original group)
              (original crossed ++ original suffix) b.unit hb locals ids quietUnits
              (rowsAt _ (by simp only [original, List.map_append]; exact List.prefix_append _ _))
            simp only [original, List.map_append, List.map_cons, List.append_assoc,
              List.cons_append, List.nil_append] at before moveB moveGroup after ⊢
            exact before.symm.trans (moveB.trans (moveGroup.trans after))⟩
      else
        none
    else
      none
  else
    none

/-- A capturing pivot `p`, gathered with the requested units after it up to the
first initializer `b` whose region it captures. -/
private structure Gathered (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre skipped : List PreparedUnit) (p : PreparedUnit) (members suffix : List PreparedUnit)
    (ids : List Nat) where
  skipped' : List PreparedUnit
  members' : List PreparedUnit
  b : PreparedUnit
  tail : List PreparedUnit
  ids' : List Nat
  shorter : ids'.length < ids.length
  equivalent : RunsAgree intrinsics ready (original (pre ++ skipped ++ [p] ++ members ++ suffix))
    (original (pre ++ skipped' ++ [p] ++ members' ++ [b] ++ tail))

/-- Walk the suffix after `p` in requested order up to the first captured
initializer. A unit not requested next moves before `p` and the members
gathered so far, by the regular linked move check. -/
private def gather? (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (pre : List PreparedUnit) (regions : List Nat) (p : PreparedUnit) :
    (skipped members suffix : List PreparedUnit) → (ids : List Nat) →
      Option (Gathered intrinsics ready pre skipped p members suffix ids)
  | _, _, [], _ | _, _, _, [] => none
  | skipped, members, u :: us, id :: ids => do
    let captured := regions.contains (u.unit.id + 1)
    if u.unit.id == id then
      if captured then
        return ⟨skipped, members, u, us, ids, by simp, by
          simp only [original, List.map_append, List.map_cons, List.append_assoc,
            List.cons_append, List.nil_append]
          exact RunsAgree.refl intrinsics ready _⟩
      let g ← gather? intrinsics ready pre regions p skipped (members ++ [u]) us ids
      return ⟨g.skipped', g.members', g.b, g.tail, g.ids', by have := g.shorter; simp; omega, by
        have later := g.equivalent
        simp only [original, List.map_append, List.map_cons, List.append_assoc, List.cons_append,
          List.nil_append] at later ⊢
        exact later⟩
    guard !captured
    let ⟨move⟩ ← (checkMove intrinsics ready (pre ++ skipped) ([p] ++ members) us u).toOption
    let g ← gather? intrinsics ready pre regions p (skipped ++ [u]) members us (id :: ids)
    return ⟨g.skipped', g.members', g.b, g.tail, g.ids', g.shorter, by
      have later := g.equivalent
      simp only [original, List.map_append, List.map_cons, List.append_assoc, List.cons_append,
        List.nil_append] at move later ⊢
      exact move.trans later⟩

/-- Match the requested order from left to right. Each move is checked against
the prefix already placed, including units moved by previous steps. -/
private def checkSchedule (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (prefixRev remaining : List PreparedUnit) :
    List Nat →
      Except StructuralRefusal (CheckedSchedule intrinsics ready (prefixRev.reverse ++ remaining))
  | [] => do
    unless remaining.isEmpty do
      throw (.unclassified "the candidate schedule omits linked units")
    return ⟨original (prefixRev.reverse ++ remaining), 0,
      RunsAgree.refl intrinsics ready (original (prefixRev.reverse ++ remaining))⟩
  | id :: rest => do
    let crossed := remaining.takeWhile (fun u => u.unit.id != id)
    match h : remaining.dropWhile (fun u => u.unit.id != id) with
    | [] =>
      throw (.unclassified s!"unit {id} is missing from the remaining linked schedule")
    | pivot :: suffix =>
      have split : remaining = crossed ++ pivot :: suffix := by
        have joined :=
          List.takeWhile_append_dropWhile (p := fun u : PreparedUnit => u.unit.id != id) (l :=
            remaining)
        rw [h] at joined
        exact joined.symm
      let regions := (pivot.nodes.get.map (·.addr.region)).filter (· != pivot.unit.id + 1)
      -- A capturer already in order needs a gather only when its successor is not requested next.
      let displaced := !crossed.isEmpty || suffix.head?.map (·.unit.id) != rest.head?
      if !regions.isEmpty && displaced then
        if let some g := gather? intrinsics ready (prefixRev.reverse ++ crossed) regions pivot [] []
            suffix rest then
          let group := pivot :: g.members'
          let crossed' := crossed ++ g.skipped'
          if let some ⟨move⟩ :=
              checkGroup? intrinsics ready prefixRev.reverse crossed' group g.tail g.b then
            have : g.ids'.length < rest.length := g.shorter
            let next ←
              checkSchedule intrinsics ready (g.b :: group.reverse ++ prefixRev) (crossed' ++ g.tail)
                g.ids'
            return ⟨next.units, next.moves + g.skipped'.length + group.length + 1, by
                have gathered := g.equivalent
                have before := move
                have after := next.equivalent
                simp only [split, group, crossed', List.reverse_cons, List.reverse_append,
                  List.reverse_reverse, List.append_assoc, List.cons_append, List.nil_append,
                  original, List.map_append, List.map_cons, List.map_nil] at gathered before after ⊢
                exact gathered.trans (before.trans after)⟩
      if hc : crossed = [] then
        let next ← checkSchedule intrinsics ready (pivot :: prefixRev) suffix rest
        return ⟨next.units, next.moves, by
            have after := next.equivalent
            simp only [split, hc, List.nil_append, List.reverse_cons, List.append_assoc,
              List.singleton_append] at after ⊢
            exact after⟩
      let ⟨move⟩ ← checkMove intrinsics ready prefixRev.reverse crossed suffix pivot
      let next ← checkSchedule intrinsics ready (pivot :: prefixRev) (crossed ++ suffix) rest
      return ⟨next.units, next.moves + 1, by
          rw [split]
          have step := move
          have tail := next.equivalent
          simp only [List.reverse_cons, List.append_assoc, List.singleton_append] at step tail ⊢
          exact step.trans tail⟩
termination_by ids => ids.length
decreasing_by all_goals simp_all <;> omega

inductive StructuralProof where
  | preservedOrder
  | singlePivot
  | multiplePivots

/-- The schedule checker also serves proof-local sequences whose executions
have already been related to the original unit lists. -/
private def checkRuns (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (source candidate : List LinkedUnit) :
    Except StructuralRefusal (Nat × PLift (RunsAgree intrinsics ready source candidate)) :=
  do
  let schedule ←
    checkSchedule intrinsics ready [] (source.map PreparedUnit.ofUnit) (candidate.map LinkedUnit.id)
  let some ⟨same⟩ :=
    sameUnits? schedule.units
      candidate | throw (.unclassified "the linked schedules differ in unit order, syntax, or scope")
  return (schedule.moves,
      ⟨by
        have scheduled := schedule.equivalent
        simp only [List.reverse_nil, List.nil_append, List.map_map, Function.comp_def,
          PreparedUnit.ofUnit, List.map_id'] at scheduled
        exact scheduled.trans (RunsAgree.of_runs fun w _ _ n => by rw [runUnits_same n same])⟩)

abbrev ScheduleResult (intrinsics : List StableIntrinsic) (source candidate : Program) :=
  (level : Guarantee) ×
    StructuralProof ×
      PLift
        (ScheduleEquivalent level (StableIntrinsic.Worlds intrinsics) source candidate ∧
          SameExports source candidate ∧
          ThrowEquivalent (StableIntrinsic.Worlds intrinsics) source candidate)

/-- Equal runs at every bound end with the same uncaught exceptions. -/
theorem throwEquivalent_of_runs {worlds : World → Prop} {source candidate : Program}
    (runs : ∀ w, worlds w → ∀ display n, runProgram w display n source = runProgram w display n candidate) :
    ThrowEquivalent worlds source candidate :=
  (preserves_of_runs runs).2

/-- Linked schedules that agree above a bound end with the same uncaught
exceptions: raise the bound of a run that throws, which keeps its result. -/
private theorem throwEquivalent_of_agree {intrinsics : List StableIntrinsic}
    {source candidate : Program} (before : CheckedLink source World.probe [])
    (after : CheckedLink candidate World.probe []) (initial : before.ready = after.ready)
    (agree : RunsAgree intrinsics before.ready (unitsOf before.linked) (unitsOf after.linked)) :
    ThrowEquivalent (StableIntrinsic.Worlds intrinsics) source candidate := by
  obtain ⟨_, bound, thrown⟩ := agree
  have units (P : Program) (link : CheckedLink P World.probe []) (w : World) (display : Display) (m : Nat) :
      runProgram w display m P = runUnits m (unitsOf link.linked) (linkState w display link.ready) :=
    run_after_link m (link.forWorld w display)
  intro w hw display v out world view
  constructor
  · rintro ⟨n, t, run, hout, hworld, hview⟩
    have raised := fuel_mono run (by simp) (Nat.le_max_left n bound)
    rw [units source before] at raised
    obtain ⟨t', run', hout', hworld', hview'⟩ :=
      (thrown w hw display (max n bound) (Nat.le_max_right _ _) v out world view).mp
        ⟨t, raised, hout, hworld, hview⟩
    refine ⟨max n bound, t', ?_, hout', hworld', hview'⟩
    rw [units candidate after, ← congrArg (linkState w display) initial]
    exact run'
  · rintro ⟨n, t, run, hout, hworld, hview⟩
    have raised := fuel_mono run (by simp) (Nat.le_max_left n bound)
    rw [units candidate after, ← congrArg (linkState w display) initial] at raised
    obtain ⟨t', run', hout', hworld', hview'⟩ :=
      (thrown w hw display (max n bound) (Nat.le_max_right _ _) v out world view).mpr
        ⟨t, raised, hout, hworld, hview⟩
    exact ⟨max n bound, t', by rw [units source before]; exact run', hout', hworld', hview'⟩

/-- Check the complete linked schedules. Callers checking additional public
interfaces can use the same linker witnesses. -/
def checkLinkedSchedules (intrinsics : List StableIntrinsic) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (recordPivots : Std.HashSet Nat) (exactProjectedSwap := false) :
    Except StructuralRefusal (ScheduleResult intrinsics source candidate) := do
  let some ⟨initial⟩ :=
    StateMatch.probe before.ready
      after.ready | throw (.unclassified "the linked initial states differ")
  let ⟨exportsEqual⟩ ←
    if checked : exportsMatchFrom before after = true then
      pure (PLift.up checked)
    else
      do
        let a ←
          (EntryExports.resolve source.entry before.linked).mapError fun why =>
              .unclassified ("original entry: " ++ why)
        let b ←
          (EntryExports.resolve candidate.entry after.linked).mapError fun why =>
              .unclassified ("candidate entry: " ++ why)
        throw (.unclassified (EntryExports.mismatch a b))
  have sameExports : SameExports source candidate :=
    sameExports_of_match fun w => by
      rw [exportsMatch_from_checked (before.forWorld w []) (after.forWorld w [])]
      exact exportsEqual
  let sourceUnits := unitsOf before.linked
  let candidateUnits := unitsOf after.linked
  if let some ⟨same⟩ := sameUnits? sourceUnits candidateUnits then
    have equivalent :
      ScheduleEquivalent .allOutcomes (StableIntrinsic.Worlds intrinsics) source candidate := by
      intro w _ display n
      rw [run_after_link n (before.forWorld w display), run_after_link n (after.forWorld w display)]
      change
        runUnits n sourceUnits (linkState w display before.ready) =
          runUnits n candidateUnits (linkState w display after.ready)
      rw [← congrArg (linkState w display) initial, runUnits_same n same]
    return ⟨.allOutcomes, .preservedOrder,
      ⟨equivalent, sameExports, throwEquivalent_of_runs equivalent⟩⟩
  if exactProjectedSwap then
    if let some ⟨runs⟩ := ExactProjectedSwap.check recordPivots before.ready sourceUnits candidateUnits then
      have equivalent :
          ScheduleEquivalent .allOutcomes (StableIntrinsic.Worlds intrinsics) source candidate := by
        intro w _ display n
        rw [run_after_link n (before.forWorld w display), run_after_link n (after.forWorld w display)]
        change runUnits n sourceUnits (linkState w display before.ready) =
          runUnits n candidateUnits (linkState w display after.ready)
        rw [← congrArg (linkState w display) initial]
        exact runs w display n
      return ⟨.allOutcomes, .singlePivot,
        ⟨equivalent, sameExports, throwEquivalent_of_runs equivalent⟩⟩
  let runs ←
    match checkRuns intrinsics before.ready sourceUnits candidateUnits with
    | .ok ok =>
      pure ok
    | .error why =>
      do
        unless
          sourceUnits.any
            (fun u =>
              match u.stmt with
              | .decl _ _ (.get (.var _) (.str _)) => true
              | .decl _ _ e@(.obj fields) =>
                PrefixProjection.nestedReads e ||
                  fields.any
                    (fun field =>
                      (field matches .init (.var _) _) || (field matches .init _ (.var _)))
              | .decl _ _ e@(.arr _) => PrefixProjection.nestedReads e
              | .decl _ _ (.binary op _ _) => op.numberArithmetic
              | _ => false) do
          throw why
        let ⟨beforeUnits, ⟨left⟩⟩ :=
          PrefixProjection.prepareExact recordPivots before.ready sourceUnits
        let ⟨afterUnits, ⟨right⟩⟩ :=
          PrefixProjection.prepareExact recordPivots before.ready candidateUnits
        let (count, ⟨middle⟩) ← checkRuns intrinsics before.ready beforeUnits afterUnits
        pure
            (count,
              PLift.up
                ((RunsAgree.of_runs fun w _ display n => left w display n).trans
                  (middle.trans (RunsAgree.of_runs fun w _ display n => (right w display n).symm))))
  have equivalent : NormalEquivalent (StableIntrinsic.Worlds intrinsics) source candidate :=
    normalEquivalent_of_bounded fun w hw display n final => by
      rw [run_after_link n (before.forWorld w display), run_after_link n (after.forWorld w display)]
      change
        runUnits n sourceUnits (linkState w display before.ready) = .ok () final ↔
          runUnits n candidateUnits (linkState w display after.ready) = .ok () final
      rw [← congrArg (linkState w display) initial]
      exact runs.2.down.1 w hw display n final
  let method :=
    match runs.1 with
    | 0 => .preservedOrder
    | 1 => .singlePivot
    | _ => .multiplePivots
  return ⟨.normalCompletion, method,
    ⟨equivalent, sameExports, throwEquivalent_of_agree before after initial runs.2.down⟩⟩

def checkStructuralSchedule (intrinsics : List StableIntrinsic) (source candidate : Program)
    (recordPivots : Std.HashSet Nat) (exactProjectedSwap := false) :
    Except StructuralRefusal (ScheduleResult intrinsics source candidate) := do
  let before ← (checkLink source).mapError fun why => .unclassified ("original linker: " ++ why)
  let after ← (checkLink candidate).mapError fun why => .unclassified ("candidate linker: " ++ why)
  checkLinkedSchedules intrinsics before after recordPivots exactProjectedSwap

end CoreJS.LinkedBehavior
