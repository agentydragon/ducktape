module

public import EsmSplit.CoreJS.ClassAliasWindow
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.FreshEnum
public import EsmSplit.CoreJS.HiddenRegion
public import EsmSplit.CoreJS.KeptPivot
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.LinkedPivotInit
public import EsmSplit.CoreJS.OrderedRun
public import EsmSplit.CoreJS.OrdinaryEnumMove
public import EsmSplit.CoreJS.PrefixProjection
public import EsmSplit.CoreJS.StateMatch
public import EsmSplit.CoreJS.StepWindow
public import EsmSplit.CoreJS.StructuralRefusal
public import EsmSplit.CoreJS.ThrowPivot

public section

namespace CoreJS.LinkedBehavior

private abbrev original (units : List PreparedUnit) :=
  units.map PreparedUnit.unit

private structure CheckedSchedule (promises : List HostPromise) (ready : State World.probe)
    (source : List PreparedUnit) where
  units : List LinkedUnit
  /-- Whether every step also relates stopping runs. -/
  stops : Bool
  equivalent : Agrees stops promises ready (source.map (·.unit)) units

/-- A completing pivot preserves all three observations when its read window is framed. -/
private theorem readsAgree {promises : List HostPromise} {ready : State World.probe}
    {pre crossed suffix : List LinkedUnit} {pivot : LinkedUnit} {reads : List Addr}
    (localStep : ∀ w, HostPromise.Worlds promises w → ∀ n,
      Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M w Flow))
    (framed : FramedReads ready pre crossed pivot reads)
    (region0 : ready.region = 0)
    (done : completionChecked promises ready reads pivot = true) :
    Agrees true promises ready (pre ++ crossed ++ [pivot] ++ suffix)
      (pre ++ [pivot] ++ crossed ++ suffix) := by
  obtain ⟨bound, completes⟩ := completionChecked_sound done
  refine ⟨⟨fun w hw display n final => ?_, bound,
    fun w hw display n hn ⟨v, out, world, view⟩ => ?_⟩,
    fun _ => ⟨bound, fun w hw display n hn ⟨out, world, view⟩ => ?_⟩⟩
  · obtain ⟨_, _, window, _⟩ := framed w display
    exact checkedReads_move n final (localStep w hw n) window
  · obtain ⟨_, _, window, hinit⟩ := framed w display
    exact checkedReads_throw n (localStep w hw n) window region0 (hinit n)
      (fun t ht => completes w hw display n hn t ht) v out world view
  · obtain ⟨_, _, window, hinit⟩ := framed w display
    exact checkedReads_stop n (localStep w hw n) window region0 (hinit n)
      (fun t ht => completes w hw display n hn t ht) out world view

/-- A checked local pivot that completes agrees on every outcome, stops included. -/
private theorem pivotAgree {promises : List HostPromise} {ready : State World.probe}
    {pre crossed suffix : List LinkedUnit} {pivot : LinkedUnit} {A : HeapNode → Prop}
    (localStep : PivotLocalFor promises pivot) (checks : KeptPivot ready pre crossed pivot A)
    (region0 : ready.region = 0) (done : completionChecked promises ready [] pivot = true) :
    Agrees true promises ready (pre ++ crossed ++ [pivot] ++ suffix)
      (pre ++ [pivot] ++ crossed ++ suffix) := by
  apply readsAgree (reads := []) (fun w hw n => Local.of_false (localStep w hw n)) _ region0 done
  intro w display
  let empty : CheckedReads _ _ _ _ [] _ := ⟨checks.forWorld w display, fun _ h => by simp at h⟩
  exact ⟨_, _, empty.window, fun _ _ _ _ h => by simp at h⟩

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
      rw [State.cellAt_put, ite_eq_right other]
      rfl
    | throw => rw [h] at hu; exact hu.elim
    | unknown | fuel | violated => trivial

/-- Local units rotate on every outcome when each is row-quiet and the run
before them keeps the binding rows of the `var` declarations among them. -/
private theorem rotateAgree {promises : List HostPromise} {ready : State World.probe}
    (pre group suffix : List LinkedUnit) (b : LinkedUnit) (hb : PivotLocalFor promises b)
    (locals : ∀ w, HostPromise.Worlds promises w → ∀ n,
      ∀ a ∈ group, b.id ≠ a.id ∧ PivotLocal w n a)
    (nodup : ((b :: group).map (·.id)).Nodup) (quiet : ∀ u ∈ b :: group, rowQuiet ready u = true)
    (rows : ∀ u ∈ b :: group, u.stmt.quietAhead = false → ∀ w display n t,
      runUnits n pre (linkState w display ready) = .ok () t → OwnCells ready u t) :
    RunsAgree promises ready (pre ++ [b] ++ group ++ suffix) (pre ++ group ++ [b] ++ suffix) := by
  refine ⟨fun w hw display n final => rotateLocal n _ final pre group suffix b (hb w hw n)
    (locals w hw n), 0, fun w hw display n _ ⟨v, out, world, view⟩ => ?_⟩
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

/-- Local units in distinct regions that each complete from a reset state
keeping their own rows as in `ready` run to completion, in any order. -/
private theorem runUnits_local_completes {w : World} {ready : State w} {n : Nat} :
    ∀ (us : List LinkedUnit), (us.map (·.id)).Nodup → (∀ u ∈ us, PivotLocal w n u) →
      (∀ u ∈ us, ∀ t : State w, PivotReady ready u [] t →
        ∃ f s, execStmt n u.env u.stmt { t with region := u.id + 1 } = .ok f s) →
      ∀ s : State w, s.region = 0 →
      (∀ u ∈ us, s.heap[u.id + 1]? = ready.heap[u.id + 1]? ∧ s.cells[u.id + 1]? = ready.cells[u.id + 1]?) →
      ∃ t, runUnits n us s = .ok () t
  | [], _, _, _, s, _, _ => ⟨s, rfl⟩
  | u :: us, nodup, locals, completes, s, region, rows => by
    have hu : u ∈ u :: us := List.mem_cons_self
    obtain ⟨f, s1, run⟩ := completes u hu s ⟨region, (rows u hu).1, (rows u hu).2, fun _ h => by simp at h⟩
    obtain ⟨H, C, rfl, _⟩ := locals u hu _ _ f s1 (Sees.refl rfl) run
    have step : unitStep n u s = .ok f (s.put (u.id + 1) H C) := by
      rw [← put_region region]
      exact runUnit_of run
    simp only [List.map_cons, List.nodup_cons] at nodup
    have rest := runUnits_local_completes us nodup.2 (fun v hv => locals v (List.mem_cons_of_mem _ hv))
      (fun v hv => completes v (List.mem_cons_of_mem _ hv)) (s.put (u.id + 1) H C) region
      (fun v hv => by
        have ne : u.id + 1 ≠ v.id + 1 := fun eq => nodup.1 (by
          rw [show u.id = v.id by omega]; exact List.mem_map_of_mem hv)
        obtain ⟨heap, cells⟩ := rows v (List.mem_cons_of_mem _ hv)
        simp only [State.put, set!_getElem?, ne, ↓reduceIte]
        exact ⟨heap, cells⟩)
    obtain ⟨t, rest⟩ := rest
    exact ⟨t, by rw [runUnits_cons_apply, step]; exact rest⟩

/-- Each unit's completion check holds above one common bound. -/
private theorem completesAll {promises : List HostPromise} {ready : State World.probe} :
    ∀ us : List LinkedUnit, (∀ u ∈ us, completionChecked promises ready [] u = true) →
      ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n → ∀ u ∈ us,
        ∀ t : State w, PivotReady (linkState w display ready) u [] t →
          ∃ f s, execStmt n u.env u.stmt { t with region := u.id + 1 } = .ok f s
  | [], _ => ⟨0, fun _ _ _ _ _ _ h => by simp at h⟩
  | u :: us, h => by
    obtain ⟨b1, c1⟩ := completionChecked_sound (h u List.mem_cons_self)
    obtain ⟨b2, c2⟩ := completesAll us fun v hv => h v (List.mem_cons_of_mem _ hv)
    refine ⟨max b1 b2, fun w hw display n hn v hv => ?_⟩
    rcases List.mem_cons.mp hv with rfl | hv
    · exact c1 w hw display n (by omega)
    · exact c2 w hw display n (by omega) v hv

/-- A rotated group whose units all complete never stops, so both orders stop
with the same effects: a stop lies before the group or after it. `rows`: after
`pre`, every rotated unit's rows are as linked. -/
private theorem rotateStops {promises : List HostPromise} {ready : State World.probe}
    (pre group suffix : List LinkedUnit) (b : LinkedUnit) (hb : PivotLocalFor promises b)
    (locals : ∀ w, HostPromise.Worlds promises w → ∀ n,
      ∀ a ∈ group, b.id ≠ a.id ∧ PivotLocal w n a)
    (nodup : ((b :: group).map (·.id)).Nodup) (bound : Nat)
    (completes : ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n → ∀ u ∈ b :: group,
      ∀ t : State w, PivotReady (linkState w display ready) u [] t →
        ∃ f s, execStmt n u.env u.stmt { t with region := u.id + 1 } = .ok f s)
    (rows : ∀ w display n (t : State w), runUnits n pre (linkState w display ready) = .ok () t →
      t.region = 0 ∧ ∀ u ∈ b :: group, t.heap[u.id + 1]? = (linkState w display ready).heap[u.id + 1]? ∧
        t.cells[u.id + 1]? = (linkState w display ready).cells[u.id + 1]?) :
    StopsAgree promises ready (pre ++ [b] ++ group ++ suffix) (pre ++ group ++ [b] ++ suffix) := by
  refine ⟨bound, fun w hw display n hn ⟨out, world, view⟩ => ?_⟩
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
    stopsAt_complete_segment (pre := pre) (a := [b] ++ group) (suffix := suffix) (linkState w display ready)
      (fun t ht => runUnits_local_completes (b :: group) nodup allLocal
        (fun u hu => completes w hw display n hn u hu) t (rows w display n t ht).1
        (rows w display n t ht).2)
      (fun t ht => runUnits_local_completes _ nodup' (fun u hu => allLocal u ((perm u).1 hu))
        (fun u hu => completes w hw display n hn u ((perm u).1 hu)) t (rows w display n t ht).1
        fun u hu => (rows w display n t ht).2 u ((perm u).1 hu))
      ok out world view

/-- The window `pre` cannot reach any rotated unit's region. -/
private def keptAll? (ready : State World.probe) (incoming : Thunk (Option (IncomingRegions ready)))
    (window : List PreparedUnit) :
    (us : List PreparedUnit) → Option (PLift (∀ u ∈ us, ∃ A, KeptPivot ready (original window) [] u.unit A))
  | [] => some ⟨fun _ h => by simp at h⟩
  | u :: us => do
    let ⟨k⟩ ← (checkWindow ready incoming window [] u.unit).toOption
    let ⟨ks⟩ ← keptAll? ready incoming window us
    return ⟨fun v hv => by
      rcases List.mem_cons.mp hv with rfl | hv
      · simpa [original] using k
      · exact ks v hv⟩

/-- After a run of window units, a kept unit's rows are as linked. -/
private theorem kept_rows {ready : State World.probe} {window : List LinkedUnit} {u : LinkedUnit}
    {A : HeapNode → Prop} (checks : KeptPivot ready window [] u A) (region0 : ready.region = 0)
    {pre : List LinkedUnit} (sub : ∀ v ∈ pre, v ∈ window) (w : World) (display : Display) (n : Nat)
    (t : State w) (run : runUnits n pre (linkState w display ready) = .ok () t) :
    t.region = 0 ∧ t.heap[u.id + 1]? = (linkState w display ready).heap[u.id + 1]? ∧
      t.cells[u.id + 1]? = (linkState w display ready).cells[u.id + 1]? := by
  have kept := checks.forWorld w display
  obtain ⟨_, heap, cells, region⟩ := KeptPivot.prefix kept pre (fun v hv => by simpa using sub v hv)
    (linkState w display ready) t kept.access run
  exact ⟨region region0, heap, cells⟩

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
      rw [State.cellAt_put, ite_eq_right away, inner pre hpre w display n t' run' c hc]
      change (s.put o #[] #[]).cellAt c = s.cellAt c
      rw [State.cellAt_put, ite_eq_right away]⟩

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

/-- A crossed `const`/`let` function initializer whose deferred body captures a
binding in the pivot's region. The body is not run while this unit is crossed. -/
private def deferredClosureCapture (pivot : LinkedUnit) (u : PreparedUnit) : Bool :=
  match u.unit.stmt with
  | .decl kind name (.func fn) =>
    kind != .var &&
      (u.unit.env.vars.lookup name).any (·.region == u.unit.id + 1) &&
      fn.free.any fun x => (u.unit.env.vars.lookup x).any (·.region == pivot.id + 1)
  | _ => false

/-- Prove a pivot can cross only closure allocations that capture it. Since
the window contains no calls, aliases, or host hand-offs, those closures cannot
observe the cell until the pivot has initialized it. The actual linked cells,
regions, completion checks, and prefix reachability are checked here. -/
private def deferredClosureMove? (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready))) (pre crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) (localStep : PivotLocalFor promises pivot.unit) (region0 : ready.region = 0) :
    Option
      (PLift
        (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
          (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  guard (!crossed.isEmpty)
  guard (crossed.all (deferredClosureCapture pivot.unit))
  let some ⟨syntaxQuiet⟩ :=
      (if h : pivot.unit.stmt.quietAhead && crossed.all (fun u => u.unit.stmt.quietAhead) then
        some (PLift.up h) else none) | none
  let some ⟨checked⟩ :=
      (if h : crossed.all (fun u => (checkedLocal? promises u.unit).isSome) then
        some (PLift.up h) else none) | none
  let some ⟨done⟩ :=
      (if h : (pivot.unit :: original crossed).all (fun u => completionChecked promises ready [] u) then
        some (PLift.up h) else none) | none
  let some ⟨nodup⟩ :=
      (if h : ((pivot.unit :: original crossed).map (·.id)).Nodup then
        some (PLift.up h) else none) | none
  let ⟨kept⟩ ← keptAll? ready incoming pre (pivot :: crossed)

  have checkedLocals : ∀ u ∈ crossed, PivotLocalFor promises u.unit := by
    intro u hu
    have check := List.all_eq_true.mp checked u hu
    exact ((checkedLocal? promises u.unit).get check).down

  have locals : ∀ w, HostPromise.Worlds promises w → ∀ n,
      ∀ u ∈ original crossed, pivot.unit.id ≠ u.id ∧ PivotLocal w n u := by
    intro w hw n u hu
    obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
    have distinct : pivot.unit.id ≠ v.unit.id := by
      intro equal
      simp only [List.map_cons, List.nodup_cons] at nodup
      exact nodup.1 (equal ▸ List.mem_map.mpr ⟨v.unit, List.mem_map.mpr ⟨v, hv, rfl⟩, rfl⟩)
    exact ⟨distinct, checkedLocals v hv w hw n⟩

  have quietParts : pivot.unit.stmt.quietAhead = true ∧
      crossed.all (fun u => u.unit.stmt.quietAhead) = true := by
    simpa only [Bool.and_eq_true] using syntaxQuiet

  have quiet : ∀ u ∈ pivot.unit :: original crossed, rowQuiet ready u = true := by
    intro u hu
    rcases List.mem_cons.mp hu with rfl | hu
    · simp [rowQuiet, quietParts.1]
    · obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
      have h := List.all_eq_true.mp quietParts.2 v hv
      simp [rowQuiet, h]

  have rows : ∀ w display n (t : State w),
      runUnits n (original pre) (linkState w display ready) = .ok () t →
        t.region = 0 ∧ ∀ u ∈ pivot.unit :: original crossed,
          t.heap[u.id + 1]? = (linkState w display ready).heap[u.id + 1]? ∧
            t.cells[u.id + 1]? = (linkState w display ready).cells[u.id + 1]? := by
    intro w display n t run
    obtain ⟨_, pivotKept⟩ := kept pivot List.mem_cons_self
    have pivotRows := kept_rows pivotKept region0 (by intro v hv; exact hv) w display n t run
    refine ⟨pivotRows.1, fun u hu => ?_⟩
    rcases List.mem_cons.mp hu with rfl | hu
    · exact pivotRows.2
    · obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
      obtain ⟨_, unitKept⟩ := kept v (List.mem_cons_of_mem _ hv)
      exact (kept_rows unitKept region0 (by intro x hx; exact hx) w display n t run).2

  have quietRows : ∀ u ∈ pivot.unit :: original crossed, u.stmt.quietAhead = false →
      ∀ w display n t,
        runUnits n (original pre) (linkState w display ready) = .ok () t → OwnCells ready u t := by
    intro u hu notQuiet
    have quietUnit : u.stmt.quietAhead = true := by
      rcases List.mem_cons.mp hu with rfl | hu
      · exact quietParts.1
      · obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
        exact List.all_eq_true.mp quietParts.2 v hv
    simp [quietUnit] at notQuiet

  return ⟨by
    have done' : ∀ u ∈ pivot.unit :: original crossed,
        completionChecked promises ready [] u = true := List.all_eq_true.mp done
    obtain ⟨bound, completes⟩ := completesAll (promises := promises) (ready := ready)
      (pivot.unit :: original crossed) done'
    let rotatedRuns := rotateAgree (ready := ready) (original pre) (original crossed)
      (original suffix) pivot.unit localStep locals nodup quiet quietRows
    let rotatedStops := rotateStops (original pre) (original crossed) (original suffix)
      pivot.unit localStep locals nodup bound completes rows
    have runs : RunsAgree promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
        (original (pre ++ [pivot] ++ crossed ++ suffix)) := by
      simpa only [original, List.map_append, List.map_cons, List.map_nil,
        List.append_assoc] using rotatedRuns.symm
    have stops : StopsAgree promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
        (original (pre ++ [pivot] ++ crossed ++ suffix)) := by
      simpa only [original, List.map_append, List.map_cons, List.map_nil,
        List.append_assoc] using rotatedStops.symm
    exact ⟨runs, fun _ => stops⟩⟩

/-- At zero fuel both nonempty schedules exhaust immediately. At positive
fuel, linking has already installed the hoists and their body steps are idle. -/
private theorem agrees_of_same_active {ready : State World.probe} {a b : List LinkedUnit}
    (ha : a ≠ []) (hb : b ≠ [])
    (same : a.filter (fun u => !u.stmt.inert) = b.filter (fun u => !u.stmt.inert)) :
    Agrees true promises ready a b := by
  apply Agrees.of_runs
  intro w _ display n
  exact HoistedFunctionLink.runUnits_same_active n (linkState w display ready) ha hb same

private def executing (us : List PreparedUnit) := us.filter fun u => !u.unit.stmt.inert

private theorem original_executing (us : List PreparedUnit) :
    original (executing us) = (original us).filter fun u => !u.stmt.inert := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    cases h : u.unit.stmt.inert <;> simpa [original, executing, h] using ih

/-- A linked closure may point into the pivot region even when every path to
it starts in an inert declaration. Keep the original linked heap, and check the
whole envelope for every prefix or crossed unit that actually executes. -/
private def checkExecutingWindow? (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready))) (pre crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) (localStep : PivotLocalFor promises pivot.unit) (root : ready.region = 0)
    (done : completionChecked promises ready [] pivot.unit = true) (cause : RegionAccessPath) :
    Option (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  let owner ← cause.root.windowUnit?
  let units := match owner.position with
    | .alreadyEvaluated => pre
    | .wouldBeCrossed => crossed
  guard (units.any fun u => u.unit.id == owner.id && u.unit.stmt.inert)
  let ⟨kept⟩ ← (checkWindow ready incoming (executing pre) (executing crossed) pivot.unit).toOption
  return ⟨by
    obtain ⟨A, checks⟩ := kept
    have moved := pivotAgree (suffix := original suffix) localStep checks root done
    have active (us : List PreparedUnit) :
        ((executing us).map PreparedUnit.unit).filter (fun u => !u.stmt.inert) =
        (us.map PreparedUnit.unit).filter (fun u => !u.stmt.inert) := by
      change (original (executing us)).filter _ = _
      rw [original_executing]
      simp [List.filter_filter, original]
    have left : Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
        (original (executing pre) ++ original (executing crossed) ++ [pivot.unit] ++ original suffix) := by
      apply agrees_of_same_active (by simp [original]) (by simp)
      simp only [original, List.map_append, List.map_cons, List.map_nil, List.filter_append, active]
    have right : Agrees true promises ready
        (original (executing pre) ++ [pivot.unit] ++ original (executing crossed) ++ original suffix)
        (original (pre ++ [pivot] ++ crossed ++ suffix)) := by
      apply agrees_of_same_active (by simp) (by simp [original])
      simp only [original, List.map_append, List.map_cons, List.map_nil, List.filter_append, active]
    exact left.trans (moved.trans right)⟩

/-- Instantiation has already initialized hoisted functions in both links. For an
inert body step, even a crossed unit that calls the function commutes with it.
An allocating initializer uses the region and capture checks, with one narrow
deferred-closure case for a closure that cannot run during the crossed window. -/
private def checkDirectMove (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed suffix : List PreparedUnit) (pivot : PreparedUnit) :
    Except StructuralRefusal
      (PLift
        (Agrees true promises ready ((pre ++ crossed ++ [pivot] ++ suffix).map (·.unit))
          ((pre ++ [pivot] ++ crossed ++ suffix).map (·.unit)))) :=
  do
  let some ⟨region0⟩ := (if h : ready.region = 0 then some (PLift.up h) else none) |
    throw (.unclassified "the linked state does not start between units")
  if inert : pivot.unit.stmt.inert = true then
    return ⟨by
      apply agrees_of_same_active (by simp) (by simp)
      simp [List.map_append, List.filter_append, inert]⟩
  let notCompleted :=
    StructuralRefusal.unclassified
      s!"unit {pivot.unit.id} may not complete ahead of crossed units: its initializer is outside the fragment proven to complete, or it may use a binding before its initialization"
  let some ⟨localStep⟩ := checkedLocal? promises pivot.unit |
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
      let checks ← match checkReads ready incoming pre crossed pivot.unit with
        | .ok ⟨standard⟩ => pure (PLift.up (show FramedReads ready (original pre) (original crossed) pivot.unit from by
            obtain ⟨_, checked⟩ := standard
            intro w display
            let window := checked.forWorld w display
            exact ⟨_, _, window.window, fun n => CheckedInit.initialized window (init.forWorld w display) n⟩))
        | .error refusal =>
          let some semantic := classAliasWindow? ready incoming pre crossed pivot.unit | throw refusal
          pure semantic
      let some ⟨done⟩ :=
        (if h : completionChecked promises ready (foreignReads pivot.unit) pivot.unit = true then
          some (PLift.up h) else none) | throw notCompleted
      return ⟨by
          simpa only [List.map_append, List.map_cons, List.map_nil] using
            readsAgree (suffix := original suffix) (fun w _ n => reads w n) checks.down region0 done⟩
    | none =>
      throw
        (.coded (.nonLocalAllocation pivot.unit.id) s!"unit {pivot.unit.id} is not a local allocating declaration")
  let some ⟨done⟩ :=
      (if h : completionChecked promises ready [] pivot.unit = true then some (PLift.up h)
        else none) | throw notCompleted
  match checkWindow ready incoming pre crossed pivot.unit with
  | .ok ⟨checks⟩ =>
    return ⟨by
        obtain ⟨A, checks⟩ := checks
        simpa only [List.map_append, List.map_cons, List.map_nil] using
          pivotAgree (suffix := original suffix) localStep checks region0 done⟩
  | .error refusal =>
    if let some ⟨_, .linkedState (some path)⟩ := refusal.regionWitness? then
      if let some proof := checkExecutingWindow? promises ready incoming pre crossed suffix pivot
          localStep region0 done path then
        return proof
    match deferredClosureMove? promises ready incoming pre crossed suffix pivot localStep region0 with
    | some ⟨agreed⟩ => return ⟨agreed⟩
    | none => throw refusal

private abbrev CheckOne (promises : List HostPromise) (ready : State World.probe) :=
  (pre crossed suffix : List PreparedUnit) → (pivot : PreparedUnit) →
    Except StructuralRefusal (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix))))

/-- Move an ordered run across the same crossed code one declaration at a time.
Each check sees the prefix produced by the previous one. -/
private def checkRun? {promises : List HostPromise} {ready : State World.probe} (checkOne : CheckOne promises ready)
    (pre crossed suffix : List PreparedUnit) :
    (group : List PreparedUnit) →
      Option
        (PLift
          (Agrees true promises ready (original (pre ++ crossed ++ group ++ suffix))
            (original (pre ++ group ++ crossed ++ suffix))))
  | [] => some ⟨by simpa using Agrees.refl true promises ready (original (pre ++ crossed ++ suffix))⟩
  | a :: rest => do
    let ⟨first⟩ ← (checkOne pre crossed (rest ++ suffix) a).toOption
    let ⟨tail⟩ ← checkRun? checkOne (pre ++ [a]) crossed suffix rest
    return ⟨by
        simp only [original, List.map_append, List.map_cons, List.append_assoc,
          List.cons_append, List.nil_append] at first tail ⊢
        exact first.trans tail⟩

/-- Postpone the observers until after the exchange in both orders. Move them
one at a time in the same order, checking completion and isolation at every
step; then exchange the pivot with the observers in the suffix. -/
private def postponeObservers? {promises : List HostPromise} {ready : State World.probe}
    (checkOne : CheckOne promises ready) (left observers rest crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) :
    Option (PLift (Agrees true promises ready (original (left ++ observers ++ rest ++ crossed ++ [pivot] ++ suffix))
      (original (left ++ observers ++ rest ++ [pivot] ++ crossed ++ suffix)))) := do
  let ⟨source⟩ ← checkRun? checkOne left (rest ++ crossed ++ [pivot]) suffix observers
  let ⟨exchange⟩ ← (checkOne (left ++ rest) crossed (observers ++ suffix) pivot).toOption
  let ⟨candidate⟩ ← checkRun? checkOne left (rest ++ [pivot] ++ crossed) suffix observers
  return ⟨by
    simp only [original, List.map_append, List.map_cons, List.append_assoc,
      List.cons_append, List.nil_append] at source exchange candidate ⊢
    exact source.symm.trans (exchange.trans candidate)⟩

private def deferredFunction (u : PreparedUnit) : Bool :=
  u.unit.stmt matches .decl _ _ (.func _) | .opaque _ _ _ _ (.closures _)

private def deferredDeclaration (u : PreparedUnit) : Bool :=
  deferredFunction u || (u.unit.stmt matches .decl _ _ (.cls ..))

/-- If postponing one observer fails, its immediate successor can join it
when the successor is a deferred declaration capturing that observer. Other
prefix and crossed units remain subject to both full frame checks. -/
private def postponePrefixCapture? (checkOne : CheckOne promises ready) (pre crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) (id : Nat) :
    Option (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  let other := fun u : PreparedUnit => u.unit.id != id
  let left := pre.takeWhile other
  match tail : pre.dropWhile other with
  | [] => none
  | observer :: rest => do
    guard (deferredDeclaration observer)
    have split : pre = left ++ observer :: rest := by
      rw [← tail]
      exact (List.takeWhile_append_dropWhile (p := other) (l := pre)).symm
    if let some ⟨proof⟩ := postponeObservers? checkOne left [observer] rest crossed suffix pivot then
      return ⟨by simpa only [split, List.append_assoc, List.singleton_append] using proof⟩
    match r : rest with
    | [] => none
    | dependent :: after_ => do
      guard (deferredDeclaration dependent &&
        dependent.nodes.get.any (fun node => node.addr.region == observer.unit.id + 1))
      let ⟨proof⟩ ← postponeObservers? checkOne left [observer, dependent] after_ crossed suffix pivot
      return ⟨by simpa only [split, r, List.append_assoc, List.cons_append, List.nil_append] using proof⟩

/-- Postpone a crossed run in both orders, exchange the pivot, then restore
the run. Every crossing uses the ordinary checked exchange. -/
private def postponeCrossedRun? (checkOne : CheckOne promises ready)
    (pre left observers right suffix : List PreparedUnit) (pivot : PreparedUnit) :
    Option (PLift (Agrees true promises ready
      (original (pre ++ left ++ observers ++ right ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ left ++ observers ++ right ++ suffix)))) := do
  let ⟨source⟩ ← checkRun? checkOne (pre ++ left) (right ++ [pivot]) suffix observers
  let ⟨exchange⟩ ← (checkOne pre (left ++ right) (observers ++ suffix) pivot).toOption
  let ⟨candidate⟩ ← match hr : right with
    | [] => some ⟨by
        simpa only [hr, List.append_nil] using
          Agrees.refl true promises ready (original (pre ++ [pivot] ++ left ++ observers ++ suffix))⟩
    | _ => checkRun? checkOne (pre ++ [pivot] ++ left) right suffix observers
  return ⟨by
    simp only [original, List.map_append, List.map_cons, List.append_assoc,
      List.cons_append, List.nil_append] at source exchange candidate ⊢
    exact source.symm.trans (exchange.trans candidate)⟩

private def directAliasOf (alias observer : PreparedUnit) : Bool :=
  match alias.unit.stmt with
  | .decl _ _ (.var name) =>
    (alias.unit.env.vars.lookup name).any fun addr => addr.region == observer.unit.id + 1
  | _ => false

/-- An immediately following alias can join its crossed closure in the
temporary postponement. Its eager read then stays after the observer's
initialization. Intervening uses of either binding still face the frame checks. -/
private def postponeCrossedCapture? (checkOne : CheckOne promises ready)
    (pre crossed suffix : List PreparedUnit) (pivot : PreparedUnit) (id : Nat) :
    Option (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  let other := fun u : PreparedUnit => u.unit.id != id
  let left := crossed.takeWhile other
  match tail : crossed.dropWhile other with
  | [] => none
  | observer :: right => do
    guard (deferredFunction observer)
    have split : crossed = left ++ observer :: right := by
      rw [← tail]
      exact (List.takeWhile_append_dropWhile (p := other) (l := crossed)).symm
    if let some ⟨proof⟩ := postponeCrossedRun? checkOne pre left [observer] right suffix pivot then
      return ⟨by simpa only [split, List.append_assoc, List.cons_append, List.nil_append] using proof⟩
    match rest : right with
    | [] => none
    | alias :: after_ => do
      guard (directAliasOf alias observer)
      let ⟨proof⟩ ← postponeCrossedRun? checkOne pre left [observer, alias] after_ suffix pivot
      return ⟨by simpa only [split, rest, List.append_assoc, List.cons_append, List.nil_append] using proof⟩

private def postponeCapture? (checkOne : CheckOne promises ready)
    (pre crossed suffix : List PreparedUnit) (pivot : PreparedUnit) (why : StructuralRefusal) :
    Option (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  let some ⟨.movedAllocation .., .windowScope ⟨id, position⟩ (.captures ..)⟩ :=
    why.regionWitness? | none
  match position with
  | .alreadyEvaluated => postponePrefixCapture? checkOne pre crossed suffix pivot id
  | .wouldBeCrossed => postponeCrossedCapture? checkOne pre crossed suffix pivot id

/-- A temporary exchange may encounter another observer of either the pivot
or the closure being postponed. Follow the capture witness for that exchange.
The depth bounds proof search. Every leaf still uses the ordinary move checks. -/
private def checkNestedCaptures (direct : CheckOne promises ready) : Nat → CheckOne promises ready
  | 0 => direct
  | depth + 1 => fun pre crossed suffix pivot => do
    match direct pre crossed suffix pivot with
    | .ok proof => return proof
    | .error why =>
      let some proof := postponeCapture? (checkNestedCaptures direct depth) pre crossed suffix pivot why |
        throw why
      return proof

/-- Applying the same unit after a checked prefix, with its still-undefined
self read replaced by a padded fallback, preserves every bounded outcome. -/
private theorem selfFallbackAgree {promises : List HostPromise} {ready : State World.probe}
    (pre suffix : List LinkedUnit) (id : Nat) (env : Env) (self : Name) (f : Func) (fallback : Expr)
    {c : Addr} (lk : env.vars.lookup self = some c)
    (kept : ∀ w display n t, runUnits n pre (linkState w display ready) = .ok () t →
      t.cellAt c = some ⟨some .undef, true⟩) :
    Agrees true promises ready
      (pre ++ (id, .decl .var self (.call (.func f) [.logical .or (.var self) fallback]), env) :: suffix)
      (pre ++ (id, .decl .var self (.call (.func f) [.seq .undef fallback]), env) :: suffix) := by
  apply Agrees.of_runs
  intro w _ display n
  apply StepWindow.sameAt (runUnits n) (unitStep n) (fun _ _ => rfl) (runUnits_append n)
  intro t ranPrefix
  have cell := kept w display n t ranPrefix
  cases n with
  | zero => rfl
  | succ n =>
    have same := FreshEnum.eval_selfFallback f fallback env self lk
      (s := { t with region := id + 1 }) cell n
    simp only [unitStep, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, runUnit, CoreJS.inRegion,
      execStmt, M.bind_apply, modifyState, same]

/-- Only try a replacement for which the ordinary pivot checker already has
a proof. Both pivot positions are prefixes of `pre ++ crossed`. -/
private def selfFallbackMove? (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready))) (pre crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) :
    Option (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  match hu : pivot.unit with
  | (id, .decl .var self (.call (.func f) [.logical .or (.var name) fallback]), env) => do
    if same : name = self then
      let projected := PreparedUnit.ofUnit (id, .decl .var self (.call (.func f) [.seq .undef fallback]), env)
      let ⟨move⟩ ← (checkDirectMove promises ready incoming pre crossed suffix projected).toOption
      let some c := env.vars.lookup self | none
      if linked : env.vars.lookup self = some c ∧ c.region = id + 1 ∧
          ready.cellAt c = some ⟨some .undef, true⟩ then
        let window := pre ++ crossed
        let ⟨rows⟩ ← checkOwnRows? pivot.unit window ready [] <|>
          checkOwnRows? pivot.unit window ready (observerRegions ready (id + 1)) <|>
          (do checkOwnRows? pivot.unit window ready (← observerClosure? ready (id + 1)))
        return ⟨by
          subst name
          have atPrefix (xs : List LinkedUnit) (hxs : xs <+: original window) (tail : List LinkedUnit) :=
            selfFallbackAgree (promises := promises) (ready := ready) xs tail id env self f fallback linked.1
              (fun w display n t h => (rows xs hxs w display n t h c (by simpa [hu] using linked.2.1)).trans linked.2.2)
          have before := atPrefix (original pre ++ original crossed) (by simp [window, original]) (original suffix)
          have after := atPrefix (original pre) (by simp [window, original]) (original crossed ++ original suffix)
          simp only [original, List.map_append, List.map_cons, List.append_assoc,
            List.cons_append, List.nil_append, projected, PreparedUnit.ofUnit, hu] at before move after ⊢
          exact before.trans (move.trans after.symm)⟩
      else none
    else none
  | _ => none

private def checkMove (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready))) (pre crossed suffix : List PreparedUnit)
    (pivot : PreparedUnit) :
    Except StructuralRefusal (PLift (Agrees true promises ready (original (pre ++ crossed ++ [pivot] ++ suffix))
      (original (pre ++ [pivot] ++ crossed ++ suffix)))) := do
  match checkDirectMove promises ready incoming pre crossed suffix pivot with
  | .ok proof => return proof
  | .error why =>
    if let some proof := selfFallbackMove? promises ready incoming pre crossed suffix pivot then
      return proof
    if let some proof := postponeCapture? (checkNestedCaptures (checkDirectMove promises ready incoming) 2)
        pre crossed suffix pivot why then
      return proof
    if let some result := OrdinaryEnum.checkMove? promises ready incoming pre crossed suffix pivot then
      return ← result
    throw why

/-- For crossed code X, a local group G and its later initializer b, prove
X G b ≃ X b G ≃ b X G ≃ b G X ≃ G b X. Only the two rotations use
local commutation; every crossing of X uses the regular linked move check.
The rotations relate stops too when every rotated unit passes the completion
check and the window before them cannot reach their regions; otherwise they
relate normal endings and throws only (`stops = false`): a rotated unit may
stop, and its local frame says nothing about a run that stops. -/
private def checkGroup? (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed group suffix : List PreparedUnit) (b : PreparedUnit) :
    Option
      ((stops : Bool) ×
        PLift
          (Agrees stops promises ready (original (pre ++ crossed ++ group ++ [b] ++ suffix))
            (original (pre ++ group ++ [b] ++ crossed ++ suffix)))) :=
  do
  let ⟨hb⟩ ← checkedLocal? promises b.unit
  -- Each rotation exchanges units that cannot throw from the states between them.
  if quiet : (b :: group).all (rowQuiet ready ·.unit) then
    if nodup : ((b :: group).map (·.unit.id)).Nodup then
      if checked : group.all (fun a => (checkedLocal? promises a.unit).isSome) then
        let ⟨rows⟩ ← checkRows? ready (pre ++ crossed) (b :: group)
        let ⟨moveB⟩ ← (checkMove promises ready incoming pre crossed (group ++ suffix) b).toOption
        let ⟨moveGroup⟩ ← checkRun? (checkMove promises ready incoming) (pre ++ [b]) crossed suffix group
        have ids : ((b.unit :: original group).map (·.id)).Nodup := by
          simpa only [original, List.map_cons, List.map_map, Function.comp_def] using nodup
        have locals : ∀ w, HostPromise.Worlds promises w → ∀ n,
            ∀ a ∈ original group, b.unit.id ≠ a.id ∧ PivotLocal w n a := by
          intro w hw n a ha
          obtain ⟨u, hu, rfl⟩ := List.mem_map.mp ha
          have ok := List.all_eq_true.mp checked u hu
          refine ⟨fun eq => ?_, ((checkedLocal? promises u.unit).get ok).down w hw n⟩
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
        have before := rotateAgree (ready := ready) (original pre ++ original crossed)
          (original group) (original suffix) b.unit hb locals ids quietUnits
          (rowsAt _ (by simp [original]))
        have after := rotateAgree (ready := ready) (original pre) (original group)
          (original crossed ++ original suffix) b.unit hb locals ids quietUnits
          (rowsAt _ (by simp only [original, List.map_append]; exact List.prefix_append _ _))
        -- The rotations also stop alike when every rotated unit completes from
        -- its rows as linked, which no unit of the window before them can reach.
        let strong : Option (PLift (StopsAgree promises ready
            (original pre ++ original crossed ++ [b.unit] ++ original group ++ original suffix)
            (original pre ++ original crossed ++ original group ++ [b.unit] ++ original suffix) ∧
          StopsAgree promises ready
            (original pre ++ [b.unit] ++ original group ++ (original crossed ++ original suffix))
            (original pre ++ original group ++ [b.unit] ++ (original crossed ++ original suffix)))) := do
          let ⟨region0⟩ ← if h : ready.region = 0 then some (PLift.up h) else none
          let ⟨done⟩ ← if h : ((b :: group).all fun u => completionChecked promises ready [] u.unit) = true then
              some (PLift.up h) else none
          let ⟨kept⟩ ← keptAll? ready incoming (pre ++ crossed) (b :: group)
          have member : ∀ u ∈ b.unit :: original group, ∃ v ∈ b :: group, v.unit = u := by
            intro u hu
            rcases List.mem_cons.mp hu with rfl | hu
            · exact ⟨b, List.mem_cons_self, rfl⟩
            · obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
              exact ⟨v, List.mem_cons_of_mem _ hv, rfl⟩
          have rowsFor : ∀ P : List LinkedUnit, (∀ v ∈ P, v ∈ original (pre ++ crossed)) →
              ∀ w display n (t : State w), runUnits n P (linkState w display ready) = .ok () t →
                t.region = 0 ∧ ∀ u ∈ b.unit :: original group,
                  t.heap[u.id + 1]? = (linkState w display ready).heap[u.id + 1]? ∧
                    t.cells[u.id + 1]? = (linkState w display ready).cells[u.id + 1]? := by
            intro P sub w display n t run
            obtain ⟨_, kb⟩ := kept b List.mem_cons_self
            refine ⟨(kept_rows kb region0 sub w display n t run).1, fun u hu => ?_⟩
            obtain ⟨v, hv, rfl⟩ := member u hu
            obtain ⟨_, kv⟩ := kept v hv
            exact (kept_rows kv region0 sub w display n t run).2
          return ⟨by
            obtain ⟨bound, completes⟩ := completesAll (promises := promises) (ready := ready)
              (b.unit :: original group) fun u hu => by
                obtain ⟨v, hv, rfl⟩ := member u hu
                exact List.all_eq_true.mp done v hv
            exact ⟨rotateStops (original pre ++ original crossed) (original group) (original suffix) b.unit
                hb locals ids bound completes
                (rowsFor _ fun v hv => by simpa [original] using hv),
              rotateStops (original pre) (original group) (original crossed ++ original suffix) b.unit
                hb locals ids bound completes
                (rowsFor _ fun v hv => by simp only [original, List.map_append, List.mem_append]; exact Or.inl hv)⟩⟩
        match strong with
        | some ⟨stopsBefore, stopsAfter⟩ =>
          return ⟨true, ⟨by
            have before : Agrees true promises ready _ _ := ⟨before, fun _ => stopsBefore⟩
            have after : Agrees true promises ready _ _ := ⟨after, fun _ => stopsAfter⟩
            simp only [original, List.map_append, List.map_cons, List.append_assoc,
              List.cons_append, List.nil_append] at before moveB moveGroup after ⊢
            exact before.symm.trans (moveB.trans (moveGroup.trans after))⟩⟩
        | none =>
          -- A prefix capture can block the rotation's stop proof even when
          -- postponing observers justifies each exchange in the requested order.
          if let some ⟨run⟩ := checkRun? (checkMove promises ready incoming) pre crossed suffix (group ++ [b]) then
            return ⟨true, ⟨by simpa only [List.append_assoc] using run⟩⟩
          return ⟨false, ⟨by
            simp only [original, List.map_append, List.map_cons, List.append_assoc,
              List.cons_append, List.nil_append] at before moveB moveGroup after ⊢
            exact (Agrees.weaken before).symm.trans (moveB.trans (moveGroup.trans (Agrees.weaken after)))⟩⟩
      else
        none
    else
      none
  else
    none

/-- A capturing pivot `p`, gathered with the requested units after it up to the
first initializer `b` whose region it captures. -/
private structure Gathered (promises : List HostPromise) (ready : State World.probe)
    (pre skipped : List PreparedUnit) (p : PreparedUnit) (members suffix : List PreparedUnit)
    (ids : List Nat) where
  skipped' : List PreparedUnit
  members' : List PreparedUnit
  b : PreparedUnit
  tail : List PreparedUnit
  ids' : List Nat
  shorter : ids'.length < ids.length
  equivalent : Agrees true promises ready (original (pre ++ skipped ++ [p] ++ members ++ suffix))
    (original (pre ++ skipped' ++ [p] ++ members' ++ [b] ++ tail))

/-- Walk the suffix after `p` in requested order up to the first captured
initializer. A unit not requested next moves before `p` and the members
gathered so far, by the regular linked move check. -/
private def gather? (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready)))
    (pre : List PreparedUnit) (regions : List Nat) (p : PreparedUnit) :
    (skipped members suffix : List PreparedUnit) → (ids : List Nat) →
      Option (Gathered promises ready pre skipped p members suffix ids)
  | _, _, [], _ | _, _, _, [] => none
  | skipped, members, u :: us, id :: ids => do
    let captured := regions.contains (u.unit.id + 1)
    if u.unit.id == id then
      if captured then
        return ⟨skipped, members, u, us, ids, by simp, by
          simp only [original, List.map_append, List.map_cons, List.append_assoc,
            List.cons_append, List.nil_append]
          exact Agrees.refl true promises ready _⟩
      let g ← gather? promises ready incoming pre regions p skipped (members ++ [u]) us ids
      return ⟨g.skipped', g.members', g.b, g.tail, g.ids', by have := g.shorter; simp; omega, by
        have later := g.equivalent
        simp only [original, List.map_append, List.map_cons, List.append_assoc, List.cons_append,
          List.nil_append] at later ⊢
        exact later⟩
    guard !captured
    let ⟨move⟩ ← (checkMove promises ready incoming (pre ++ skipped) ([p] ++ members) us u).toOption
    let g ← gather? promises ready incoming pre regions p (skipped ++ [u]) members us (id :: ids)
    return ⟨g.skipped', g.members', g.b, g.tail, g.ids', g.shorter, by
      have later := g.equivalent
      simp only [original, List.map_append, List.map_cons, List.append_assoc, List.cons_append,
        List.nil_append] at move later ⊢
      exact move.trans later⟩

/-- Match the requested order from left to right. Each move is checked against
the prefix already placed, including units moved by previous steps. -/
private def checkSchedule (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready)))
    (prefixRev remaining : List PreparedUnit) :
    List Nat →
      Except StructuralRefusal (CheckedSchedule promises ready (prefixRev.reverse ++ remaining))
  | [] => do
    unless remaining.isEmpty do
      throw (.unclassified "the candidate schedule omits linked units")
    return ⟨original (prefixRev.reverse ++ remaining), true,
      Agrees.refl true promises ready (original (prefixRev.reverse ++ remaining))⟩
  | id :: rest => do
    match PreparedUnit.selectPivot? remaining id rest.head? with
    | none =>
      throw (.unclassified s!"unit {id} is missing from the remaining linked schedule")
    | some ⟨crossed, pivot, suffix, regions, split, _⟩ =>
      if !regions.isEmpty then
        if let some g := gather? promises ready incoming (prefixRev.reverse ++ crossed) regions pivot [] []
            suffix rest then
          let group := pivot :: g.members'
          let crossed' := crossed ++ g.skipped'
          if let some ⟨rotated, ⟨move⟩⟩ :=
              checkGroup? promises ready incoming prefixRev.reverse crossed' group g.tail g.b then
            have : g.ids'.length < rest.length := g.shorter
            let next ←
              checkSchedule promises ready incoming (g.b :: group.reverse ++ prefixRev) (crossed' ++ g.tail)
                g.ids'
            return ⟨next.units, rotated && next.stops, by
                have gathered := g.equivalent
                have before := move
                have after := next.equivalent
                simp only [split, group, crossed', List.reverse_cons, List.reverse_append,
                  List.reverse_reverse, List.append_assoc, List.cons_append, List.nil_append,
                  original, List.map_append, List.map_cons] at gathered before after ⊢
                exact gathered.trans (before.trans after)⟩
      if hc : crossed = [] then
        let next ← checkSchedule promises ready incoming (pivot :: prefixRev) suffix rest
        return ⟨next.units, next.stops, by
            have after := next.equivalent
            simp only [split, hc, List.nil_append, List.reverse_cons, List.append_assoc,
              List.singleton_append] at after ⊢
            exact after⟩
      let ⟨move⟩ ←
        match checkMove promises ready incoming prefixRev.reverse crossed suffix pivot with
        | .ok move => pure move
        | .error why => do
          -- From the candidate order, move each crossed unit back ahead of the
          -- pivot. Each inverse check sees the prefix left by the previous one.
          let some ⟨reverse⟩ :=
            checkRun? (checkMove promises ready incoming) prefixRev.reverse [pivot] suffix crossed | throw why
          pure ⟨reverse.symm⟩
      let next ← checkSchedule promises ready incoming (pivot :: prefixRev) (crossed ++ suffix) rest
      return ⟨next.units, true && next.stops, by
          rw [split]
          have step := move
          have tail := next.equivalent
          simp only [List.reverse_cons, List.append_assoc, List.singleton_append] at step tail ⊢
          exact step.trans tail⟩
termination_by ids => ids.length
decreasing_by all_goals simp_all <;> omega

/-- The schedule checker also serves proof-local sequences whose executions
have already been related to the original unit lists. -/
private def checkRuns (promises : List HostPromise) (ready : State World.probe)
    (incoming : Thunk (Option (IncomingRegions ready))) (source candidate : List LinkedUnit) :
    Except StructuralRefusal ((stops : Bool) × PLift (Agrees stops promises ready source candidate)) :=
  do
  let schedule ←
    checkSchedule promises ready incoming [] (PreparedUnit.ofUnits source)
      (candidate.map LinkedUnit.id)
  let ⟨same⟩ ← (compareUnits schedule.units candidate).mapError fun mismatch =>
    let difference := mismatch.get
    StructuralRefusal.linkedSchedule difference difference.reason
  return ⟨schedule.stops,
      ⟨by
        have scheduled := schedule.equivalent
        simp only [List.reverse_nil, List.nil_append, PreparedUnit.ofUnits_units] at scheduled
        have joined := scheduled.trans (Agrees.of_runs (b := candidate) fun w _ _ n => by rw [runUnits_same n same])
        rwa [Bool.and_true] at joined⟩⟩

structure ScheduleResult (promises : List HostPromise) (source candidate : Program) where
  strength : Strength
  exports : SameExports source candidate
  holds : strength.Holds (HostPromise.Worlds promises) source candidate

/-- Compare the complete states at a common sufficient budget, including
the addresses allocated in each unit's region. Monotonicity transports
those states back to any budget where both original schedules finish.
Below their common threshold both return fuel, regardless of the depth
of the literals used in the sufficient-budget comparison. -/
theorem exactAtDepth {w : World} {s : State w} {a b : List LinkedUnit} {d bound : Nat}
    (left : ∀ n, if d ≤ n then ∃ t, runUnits n a s = .ok () t else runUnits n a s = .fuel)
    (right : ∀ n, if d ≤ n then ∃ t, runUnits n b s = .ok () t else runUnits n b s = .fuel)
    (agree : ∀ m, bound ≤ m → ∀ t, runUnits m a s = .ok () t ↔ runUnits m b s = .ok () t)
    (n : Nat) : runUnits n a s = runUnits n b s := by
  have ha := left n
  have hb := right n
  by_cases enough : d ≤ n
  · simp only [enough, ↓reduceIte] at ha hb
    obtain ⟨t, ht⟩ := ha
    obtain ⟨u, hu⟩ := hb
    have up := Nat.le_max_left n bound
    rcases runUnits_le up a s with short | ea
    · rw [ht] at short; contradiction
    rcases runUnits_le up b s with short | eb
    · rw [hu] at short; contradiction
    exact ht.trans (((agree _ (Nat.le_max_right _ _) t).mp (ea.symm.trans ht)).symm.trans eb.symm)
  · simp only [enough, ↓reduceIte] at ha hb
    exact ha.trans hb.symm

/-- Full linked schedules, including inert declarations. Placement already
has these lists. Source-write filtering, projection and fuel checks must
all see the rows installed by the same two links. -/
structure LinkedRows {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe []) where
  left : List LinkedUnit
  right : List LinkedUnit
  left_eq : unitsOf before.linked = left
  right_eq : unitsOf after.linked = right

def LinkedRows.ofLinks {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe []) :
    LinkedRows before after :=
  ⟨unitsOf before.linked, unitsOf after.linked, rfl, rfl⟩

/-- Evidence about the installed full rows, before lifting across the program links.
Projection bounds never change the published fuel of an exact comparison. -/
inductive RowAgreement (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Strength → Prop where
  | exactRuns (runs : ∀ w, HostPromise.Worlds ps w → ∀ d n,
      runUnits n us (linkState w d s) = runUnits n vs (linkState w d s)) : RowAgreement ps s us vs .allOutcomes
  | projected {a b : List LinkedUnit} {bound : Nat} {stops : Bool}
      (left : ∀ w, HostPromise.Worlds ps w → ∀ d n, bound ≤ n →
        runUnits n us (linkState w d s) = runUnits n a (linkState w d s))
      (right : ∀ w, HostPromise.Worlds ps w → ∀ d n, bound ≤ n →
        runUnits n vs (linkState w d s) = runUnits n b (linkState w d s))
      (middle : Agrees stops ps s a b) : RowAgreement ps s us vs (if stops then .upToStop else .endings)

/-- The two links and original export cells are checked once. Filtering host
assumptions only restricts the domain of the retained row proof. -/
structure LinkedRows.Certificate (ps : List HostPromise) (rows : LinkedRows before after) (level : Strength) : Prop where
  ready : before.ready = after.ready
  agreement : ∃ effective, (∀ w, HostPromise.Worlds ps w → HostPromise.Worlds effective w) ∧
    RowAgreement effective before.ready rows.left rows.right level

theorem LinkedRows.Certificate.mono {rows : LinkedRows before after} (c : rows.Certificate ps level)
    (admit : ∀ w, HostPromise.Worlds qs w → HostPromise.Worlds ps w) : rows.Certificate qs level := by
  obtain ⟨effective, ok, proof⟩ := c.agreement
  exact ⟨c.ready, effective, fun w hw => ok w (admit w hw), proof⟩

structure PreparedResult (ps : List HostPromise) {source candidate : Program}
    {before : CheckedLink source World.probe []} {after : CheckedLink candidate World.probe []}
    (rows : LinkedRows before after) where
  strength : Strength
  exports : SameExports source candidate
  certificate : rows.Certificate ps strength

/-- A projected comparison only needs to establish equal completed states
above its bound. The original rows, not the projections, determine fuel. -/
private def denseExact? (promises : List HostPromise) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (rows : LinkedRows before after) (bound : Nat)
    (agree : ∀ w, HostPromise.Worlds promises w → ∀ display m, bound ≤ m → ∀ t,
      runUnits m rows.left (linkState w display before.ready) = .ok () t ↔
      runUnits m rows.right (linkState w display before.ready) = .ok () t) :
    Option (PLift (RowAgreement promises before.ready rows.left rows.right .allOutcomes)) := do
  let ⟨d, ⟨first⟩⟩ ← PrefixProjection.denseDepth? promises before.ready rows.left
  let ⟨k, ⟨second⟩⟩ ← PrefixProjection.denseDepth? promises before.ready rows.right
  if same : d = k then
    return ⟨.exactRuns (by
      intro w hw display n
      subst k
      exact exactAtDepth (first w hw display) (second w hw display) (agree w hw display) n)⟩
  else none

/-- Replay the layout script on closed dense declarations without a pivot
search. Flattened literals are valid only above both projection bounds. -/
def checkDenseExchangeRows? (promises : List HostPromise) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (plan : Option (List Nat))
    (rows : LinkedRows before after := .ofLinks before after) :
    Option (PLift (RowAgreement promises before.ready rows.left rows.right .allOutcomes)) := do
  let ⟨a, i, ⟨left⟩⟩ := PrefixProjection.prepareAtOrAbove true promises {} before.ready rows.left
  let ⟨b, j, ⟨right⟩⟩ := PrefixProjection.prepareAtOrAbove true promises {} before.ready rows.right
  -- Dense depth accepts only arrays and scalar literals. A string += row
  -- cannot pass that check; keep its replay in the general schedule audit.
  let (_, ⟨trace⟩) ← (ExactProjectedSwap.checkTraceUsing
    (ExactProjectedSwap.liftRule (fun _ => True) ExactProjectedSwap.discardArray)
    before.ready (fun _ => none) a b plan).toOption
  denseExact? promises before after rows (max i j) (by
    intro w hw display m enough t
    rw [left w hw display m (Nat.le_trans (Nat.le_max_left _ _) enough),
      right w hw display m (Nat.le_trans (Nat.le_max_right _ _) enough),
      ExactProjectedSwap.TraceFor.runs trace w trivial display m])

private theorem projectedHolds {promises : List HostPromise} {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (rows : LinkedRows before after) (initial : before.ready = after.ready)
    (a b : List LinkedUnit) (bound : Nat)
    (left : ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
      runUnits n rows.left (linkState w display before.ready) = runUnits n a (linkState w display before.ready))
    (right : ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
      runUnits n rows.right (linkState w display before.ready) = runUnits n b (linkState w display before.ready))
    (stops : Bool) (middle : Agrees stops promises before.ready a b) :
    (if stops then Strength.upToStop else .endings).Holds (HostPromise.Worlds promises) source candidate := by
  have bridge {w : World} (hw : HostPromise.Worlds promises w) (display : Display)
      (Q : Res w Unit → Prop) (noFuel : ¬ Q .fuel) (minimum : Nat)
      (agree : ∀ n, minimum ≤ n →
        (Q (runUnits n a (linkState w display before.ready)) ↔ Q (runUnits n b (linkState w display before.ready)))) :
      (∃ n, Q (runProgram w display n source)) ↔ ∃ n, Q (runProgram w display n candidate) := by
    apply observations_iff_of_agree_above (max bound minimum) Q noFuel
    intro n enough
    rw [run_after_link n (before.forWorld w display), run_after_link n (after.forWorld w display)]
    change Q (runUnits n (unitsOf before.linked) (linkState w display before.ready)) ↔
      Q (runUnits n (unitsOf after.linked) (linkState w display after.ready))
    rw [rows.left_eq, rows.right_eq, ← congrArg (linkState w display) initial,
      left w hw display n (by omega), right w hw display n (by omega)]
    exact agree n (by omega)
  have preserved : Preserves (HostPromise.Worlds promises) source candidate := by
    constructor
    · intro w hw display final
      exact bridge hw display (fun r => r = .ok () final ∧ Res.ok () final ≠ .fuel)
        (by simp) 0 fun n _ => and_congr_left fun _ => middle.1.1 w hw display n final
    · intro w hw display v out world view
      obtain ⟨minimum, thrown⟩ := middle.1.2
      exact and_congr_right fun _ =>
        bridge hw display (fun r => ∃ t, r = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t v = view)
          (by simp) minimum fun n enough => thrown w hw display n enough ⟨v, out, world, view⟩
  split
  next enabled =>
    refine ⟨preserved, ?_⟩
    intro w hw display out world view
    obtain ⟨minimum, stopped⟩ := middle.2 enabled
    obtain ⟨thrownMinimum, thrown⟩ := middle.1.2
    exact bridge hw display (fun r => r.StopsWith out world view) (by simp [Res.StopsWith])
      (max minimum thrownMinimum) fun n enough =>
        or_congr (stopped w hw display n (by omega) ⟨out, world, view⟩)
          (exists_congr fun kind => exists_congr fun msg =>
            thrown w hw display n (by omega) ⟨.error kind msg, out, world, view⟩)
  next => exact preserved

theorem LinkedRows.Certificate.holds {before : CheckedLink source World.probe []}
    {after : CheckedLink candidate World.probe []} {rows : LinkedRows before after}
    (c : rows.Certificate ps level) : level.Holds (HostPromise.Worlds ps) source candidate := by
  obtain ⟨initial, effective, admit, proof⟩ := c
  apply Strength.Holds.mono _ admit
  cases proof with
  | exactRuns runs =>
    intro w hw display n
    rw [run_after_link n (before.forWorld w display), run_after_link n (after.forWorld w display)]
    change runUnits n (unitsOf before.linked) (linkState w display before.ready) =
      runUnits n (unitsOf after.linked) (linkState w display after.ready)
    rw [rows.left_eq, rows.right_eq, ← initial]
    exact runs w hw display n
  | projected left right middle => exact projectedHolds before after rows initial _ _ _ left right _ middle

def checkDenseExchange? (promises : List HostPromise) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (initial : before.ready = after.ready) (plan : Option (List Nat))
    (rows : LinkedRows before after := .ofLinks before after) :
    Option (PLift (Strength.allOutcomes.Holds (HostPromise.Worlds promises) source candidate)) := do
  let ⟨proof⟩ ← checkDenseExchangeRows? promises before after plan rows
  return ⟨(LinkedRows.Certificate.mk (rows := rows) initial ⟨promises, fun _ hw => hw, proof⟩).holds⟩

private def finishProjected {promises : List HostPromise} {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (rows : LinkedRows before after) (initial : before.ready = after.ready) (exports : SameExports source candidate)
    (a b : List LinkedUnit) (bound : Nat)
    (left : ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
      runUnits n rows.left (linkState w display before.ready) = runUnits n a (linkState w display before.ready))
    (right : ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
      runUnits n rows.right (linkState w display before.ready) = runUnits n b (linkState w display before.ready))
    (stops : Bool) (middle : Agrees stops promises before.ready a b) :
    PreparedResult promises rows := by
  exact match denseExact? promises before after rows bound (by
    intro w hw display m enough t
    rw [left w hw display m enough, right w hw display m enough]
    exact middle.1.1 w hw display m t) with
  | some ⟨proof⟩ => ⟨.allOutcomes, exports, initial, promises, fun _ hw => hw, proof⟩
  | none => ⟨_, exports, initial, promises, fun _ hw => hw, .projected left right middle⟩

/-- Compare the linked initial states and entry exports before checking the unit order. -/
private def checkSchedulesWith (promises : List HostPromise) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (rows : LinkedRows before after) (recordPivots : Std.HashSet Nat) (exactProjectedSwap := false)
    (incoming : Thunk (Option (IncomingRegions before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? before.ready)
    (initial : Thunk (Option (PLift (before.ready = after.ready))) :=
      Thunk.mk fun _ => StateMatch.probe before.ready after.ready) :
    Except StructuralRefusal (PreparedResult promises rows) := do
  let some ⟨initial⟩ := initial.get | throw (.unclassified "the linked initial states differ")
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
  let sourceUnits := rows.left
  let candidateUnits := rows.right
  let finishExact (runs : ∀ w display n,
      runUnits n sourceUnits (linkState w display before.ready) =
        runUnits n candidateUnits (linkState w display before.ready)) : PreparedResult promises rows :=
    ⟨.allOutcomes, sameExports, initial, promises, fun _ hw => hw, .exactRuns (fun w _ => runs w)⟩
  if let some ⟨same⟩ := sameUnits? sourceUnits candidateUnits then
    return finishExact fun _ _ n => congrFun (runUnits_same n same) _
  if exactProjectedSwap then
    if let some ⟨runs⟩ := ExactProjectedSwap.check recordPivots before.ready sourceUnits candidateUnits then
      return finishExact runs
  match checkRuns promises before.ready incoming sourceUnits candidateUnits with
  | .ok ⟨stops, ⟨middle⟩⟩ =>
    return finishProjected before after rows initial sameExports sourceUnits candidateUnits 0
      (fun _ _ _ _ _ => rfl) (fun _ _ _ _ _ => rfl) stops middle
  | .error why =>
    let arraySpread := promises.contains .nativeArrayIteration
    unless
      sourceUnits.any
        (fun u =>
          match u.stmt with
          | .decl _ _ (.get (.var _) (.str _)) => true
          | .decl _ _ e@(.hasProp ..) | .decl _ _ e@(.cond ..)
          | .decl _ _ e@(.get ..) => PrefixProjection.memberRead e
          | .decl _ _ e@(.obj fields) =>
            PrefixProjection.nestedReads e ||
              fields.any
                (fun field =>
                  (field matches .init (.var _) _) || (field matches .init _ (.var _)))
          | .decl _ _ e@(.arr _) => PrefixProjection.nestedReads e ||
              (arraySpread && PrefixProjection.variableSpread e)
          | .decl _ _ (.binary op _ _) => op.numberArithmetic
          | .decl _ _ (.unary .toString _) => true
          | _ => false) do
      throw why
    let projected
        (leftReceiver rightReceiver : Option (PrefixProjection.RecordReceiver before.ready)) :
        Except StructuralRefusal (PreparedResult promises rows) := do
      let project (units : List LinkedUnit) (keepOriginal : Std.HashSet Nat) receiver :=
        PrefixProjection.prepareAtOrAbove true promises recordPivots before.ready units
          (keepOriginal := keepOriginal) (receiver := receiver)
      let sourceProjection := project sourceUnits {} leftReceiver
      let candidateProjection := project candidateUnits {} rightReceiver
      let keepOriginal := unmatchedUnitIds sourceProjection.1 candidateProjection.1
      let ⟨beforeUnits, beforeBound, ⟨left⟩⟩ :=
        if keepOriginal.isEmpty then sourceProjection else project sourceUnits keepOriginal leftReceiver
      let ⟨afterUnits, afterBound, ⟨right⟩⟩ :=
        if keepOriginal.isEmpty then candidateProjection else project candidateUnits keepOriginal rightReceiver
      let ⟨stops, ⟨middle⟩⟩ ← checkRuns promises before.ready incoming beforeUnits afterUnits
      return finishProjected before after rows initial sameExports beforeUnits afterUnits (max beforeBound afterBound)
        (fun w hw display n hn => left w hw display n (by simpa using (Nat.le_trans (Nat.le_max_left _ _) hn)))
        (fun w hw display n hn => right w hw display n (by simpa using (Nat.le_trans (Nat.le_max_right _ _) hn)))
        stops middle
    match projected none none with
    | .ok result => return result
    | .error reason =>
      let some (.nonLocalAllocation pivot) := reason.reasonCode | throw reason
      let receiver := fun units checkFactory =>
        PrefixProjection.recordReceiver? before.ready incoming units pivot checkFactory
      let left := receiver sourceUnits false
      let right := receiver candidateUnits false
      if left.isSome || right.isSome then
        if let .ok result := projected left right then return result
      let leftFactory := receiver sourceUnits true
      let rightFactory := receiver candidateUnits true
      if leftFactory.isSome || rightFactory.isSome then
        if let .ok result := projected (leftFactory.or left) (rightFactory.or right) then return result
      throw reason

/-- A top-level property store or deletion has an explicit receiver. Computed keys
can overwrite any property for that receiver. -/
private def propertyMutation? : Expr → Option (Expr × Expr)
  | .assign (.member base key) _ | .assignOp (.member base key) _ _
  | .assignLogical (.member base key) _ _ | .update (.member base key) _ _
  | .delete base key => some (base, key)
  | _ => none

/-- Source writes cannot justify a stable property snapshot. Track direct bindings
and aliases by linked cell, independently of their spelling in different modules. -/
private def writtenReads (promises : List HostPromise) (units : List LinkedUnit) : List HostRef := Id.run do
  let refs := (HostPromise.premisesFor promises).refs
  if refs.isEmpty then return []
  let mut aliases : Std.HashMap Addr String := {}
  let mut written : List HostRef := []
  for u in units do
    let receiver (base : Expr) : Option String := do
      match base with
      | .prim (.globalRef name) [] =>
        let .identity id ← refs.lookup (.binding name) | none
        return id
      | .var name => aliases.get? (← u.env.vars.lookup name)
      | _ => none
    let some e := (match u.stmt with
      | .expr e | .decl _ _ e => some e
      | _ => none) | continue
    if let .decl _ name _ := u.stmt then
      if let some id := receiver e then
        if let some cell := u.env.vars.lookup name then aliases := aliases.insert cell id
    if let some (base, key) := propertyMutation? e then
      if let some id := receiver base then
        let known := match key with | .str text => text.toString? | _ => none
        for (r, _) in refs do
          if let .property owner k := r then
            if owner == id && known.all (· == k) then written := written.insert r
  return written

/-- Check schedules from two existing links. Operations can reuse the source's
incoming-region index across candidates and the initial-state comparison for
this pair. The result covers entry exports; the graph checker uses the same
links to check the other public interfaces.

Drop host reads contradicted by visible source writes before checking the
schedule. A proof using fewer assumptions still holds under the supplied contract. -/
def checkLinkedRows (promises : List HostPromise) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (recordPivots : Std.HashSet Nat) (exactProjectedSwap := false)
    (incoming : Thunk (Option (IncomingRegions before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? before.ready)
    (initial : Thunk (Option (PLift (before.ready = after.ready))) :=
      Thunk.mk fun _ => StateMatch.probe before.ready after.ready)
    (rows : LinkedRows before after := .ofLinks before after) :
    Except StructuralRefusal (PreparedResult promises rows) := do
  let written := writtenReads promises rows.left
  if written.isEmpty then
    return ← checkSchedulesWith promises before after rows recordPivots exactProjectedSwap incoming initial
  let ⟨kept, valid⟩ := HostPromise.withoutReads written promises
  let result ← checkSchedulesWith kept before after rows recordPivots exactProjectedSwap incoming initial
  return ⟨result.strength, result.exports, result.certificate.mono valid⟩

def checkLinkedSchedules (promises : List HostPromise) {source candidate : Program}
    (before : CheckedLink source World.probe []) (after : CheckedLink candidate World.probe [])
    (recordPivots : Std.HashSet Nat) (exactProjectedSwap := false)
    (incoming : Thunk (Option (IncomingRegions before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? before.ready)
    (initial : Thunk (Option (PLift (before.ready = after.ready))) :=
      Thunk.mk fun _ => StateMatch.probe before.ready after.ready)
    (rows : LinkedRows before after := .ofLinks before after) :
    Except StructuralRefusal (ScheduleResult promises source candidate) := do
  let result ← checkLinkedRows promises before after recordPivots exactProjectedSwap incoming initial rows
  return ⟨result.strength, result.exports, result.certificate.holds⟩

/-- Link both programs and check their schedules. Call `checkLinkedSchedules`
directly if the caller already has both checked links. -/
def checkStructuralSchedule (promises : List HostPromise) (source candidate : Program)
    (recordPivots : Std.HashSet Nat) (exactProjectedSwap := false) :
    Except StructuralRefusal (ScheduleResult promises source candidate) := do
  let before ← (checkLink source).mapError fun why => .unclassified ("original linker: " ++ why)
  let after ← (checkLink candidate).mapError fun why => .unclassified ("candidate linker: " ++ why)
  checkLinkedSchedules promises before after recordPivots exactProjectedSwap

end CoreJS.LinkedBehavior
