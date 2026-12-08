import EsmSplit.CoreJS.InitializerCallBody
import EsmSplit.CoreJS.KeptPivot
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.StateMatch
import EsmSplit.CoreJS.Split

/-! Compose a private initializer call with the real linked startup schedule.
The helper's declaration runs before the original initializer site. The
unchanged statements cannot see its private region, whether the helper has
been initialized yet or not. -/

namespace CoreJS.InitializerCallBody

open LinkedBehavior

private theorem stepKeepsRows {w : World} {s t : State w} {u : LinkedUnit}
    {q n : Nat} {f : Flow} (hq : q ≠ 0) (safe : IsolatedUnit q u)
    (access : Access [] (Outside q) s) (run : runUnit n u.env u.id u.stmt s = .ok f t) :
    t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]? := by
  obtain ⟨inner, evaluated, rfl⟩ := runUnit_ok run
  let e := u.env.capture u.stmt.free
  have frames := evaluatorFrames w hq (R := fun _ => False) (fun _ _ h => h) n
  have framed := frames.stmt [] e u.stmt safe.2
  rw [capture_faithful n u.env u.stmt u.stmt.free (fun _ h => h)] at framed
  have keeps := framed.preserves { s with region := u.id + 1 }
    (LinkedBehavior.Access.withRegion access _) ⟨safe.1, trivial⟩
  rw [evaluated] at keeps
  exact ⟨keeps.heap, keeps.cells⟩

private theorem frameUnits {w : World} {q : Nat} (hq : q ≠ 0) (n : Nat)
    (units : List LinkedUnit) (safe : ∀ u ∈ units, IsolatedUnit q u)
    (s : State w) (access : Access [] (Outside q) s) (H : Array Obj) (C : Array Binding) :
    runUnits n units (s.put q H C) = (runUnits n units s).put q H C ∧
      ∀ t, runUnits n units s = .ok () t →
        Access [] (Outside q) t ∧ t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]? := by
  induction units generalizing s with
  | nil =>
    refine ⟨rfl, ?_⟩
    intro t run
    cases run
    exact ⟨access, rfl, rfl⟩
  | cons u rest ih =>
    have isolated := safe u List.mem_cons_self
    have tails : ∀ v ∈ rest, IsolatedUnit q v := fun v mem => safe v (List.mem_cons_of_mem _ mem)
    have step := unit_restore (n := n) hq isolated access H C
    obtain ⟨id, stmt, env⟩ := u
    simp only [runUnits, M.bind_apply, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt] at step ⊢
    rw [step.1]
    cases run : runUnit n env id stmt s with
    | ok flow t =>
      have later := ih tails t (step.2 _ _ run)
      have rows := stepKeepsRows hq isolated access run
      exact ⟨later.1, fun final done => by
        obtain ⟨access', heap, cells⟩ := later.2 final done
        exact ⟨access', heap.trans rows.1, cells.trans rows.2⟩⟩
    | throw | unknown | fuel | violated => simp [Res.put]

/-- A ready state's private rows remain empty in the source. The target may
have both predeclared rows and different rows after evaluating its provider. -/
private def Walk (q : Nat) (s : State w) : Prop :=
  Access [] (Outside q) s ∧ q < s.heap.size ∧ q < s.cells.size

private theorem Walk.after {q : Nat} {s t : State w} (walk : Walk q s)
    (keep : Access [] (Outside q) t ∧ t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]?) :
    Walk q t :=
  ⟨keep.1, (lt_iff_of_getElem? keep.2.1).mpr walk.2.1,
    (lt_iff_of_getElem? keep.2.2).mpr walk.2.2⟩

private theorem runUnits_atZero {w : World} {n : Nat} (units : List LinkedUnit)
    {s t : State w} (atZero : s.region = 0) (run : runUnits n units s = .ok () t) :
    t.region = 0 := by
  induction units generalizing s with
  | nil => cases run; exact atZero
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [runUnits, M.bind_apply] at run
    cases step : runUnit n env id stmt s with
    | ok f s' =>
      have ⟨_, _, atZero'⟩ := runUnit_ok step
      exact ih (s := s') (by rw [atZero']) (by simpa [step] using run)
    | throw | unknown | fuel | violated => simp [step] at run

private def runWithPivotFuel (regular pivot : Nat) (before : List LinkedUnit)
    (site : LinkedUnit) (after : List LinkedUnit) : M w Unit := do
  runUnits regular before
  let _ ← runUnit pivot site.env site.id site.stmt
  runUnits regular after

private theorem Res.put_clear (result : Res w α) (q : Nat) (H : Array Obj) (C : Array Binding) :
    (result.put q H C).put q #[] #[] = result.put q #[] #[] := by
  cases result <;> simp [Res.put, State.put_put]

/-- Check the candidate startup schedule against a source run with a separate
budget for the selected initializer. Forgetting only the helper's private
rows compares normal results, throws, and model stops even when they occur
before the helper's declaration. -/
theorem sameSiteSchedule {w : World} {q : Nat} (hq : q ≠ 0)
    {s : State w} (access : Access [] (Outside q) s)
    (heapBounds : q < s.heap.size) (cellBounds : q < s.cells.size) (atZero : s.region = 0)
    {pre middle tail pre' middle' tail' : List LinkedUnit} {site site' provider : LinkedUnit}
    (samePre : SameUnits pre pre') (sameMiddle : SameUnits middle middle')
    (sameTail : SameUnits tail tail')
    (safe : ∀ unit ∈ pre ++ middle ++ site :: tail, IsolatedUnit q unit)
    (preHeap postHeap : Array Obj) (preCells postCells : Array Binding)
    (install : ∀ t : State w, q < t.heap.size → q < t.cells.size → t.region = 0 → ∀ fuel,
      runUnit (fuel + 5) provider.env provider.id provider.stmt (t.put q preHeap preCells) =
        .ok .normal (t.put q postHeap postCells))
    (call : ∀ t : State w, q < t.heap.size → q < t.cells.size → ∀ fuel,
      runUnit (fuel + 5) site'.env site'.id site'.stmt (t.put q postHeap postCells) =
        runUnit (fuel + 1) site.env site.id site.stmt (t.put q postHeap postCells))
    (fuel : Nat) :
    (runUnits (fuel + 5) (pre' ++ provider :: (middle' ++ site' :: tail'))
        (s.put q preHeap preCells)).put q #[] #[] =
      (runWithPivotFuel (fuel + 5) (fuel + 1) (pre ++ middle) site tail s).put q #[] #[] := by
  have beforeSafe : ∀ u ∈ pre, IsolatedUnit q u := fun u mem => safe u (by simp [mem])
  have middleSafe : ∀ u ∈ middle, IsolatedUnit q u := fun u mem => safe u (by simp [mem])
  have siteSafe : IsolatedUnit q site := safe site (by simp)
  have tailSafe : ∀ u ∈ tail, IsolatedUnit q u := fun u mem => safe u (by simp [mem])
  have before := frameUnits hq (fuel + 5) pre beforeSafe s access preHeap preCells
  simp only [runWithPivotFuel, runUnits_append, M.bind_apply,
    ← runUnits_same (fuel + 5) samePre, before.1]
  cases a : runUnits (fuel + 5) pre s with
  | ok _ t =>
    obtain ⟨tAccess, tHeap, tCells⟩ := Walk.after ⟨access, heapBounds, cellBounds⟩ (before.2 t a)
    simp only [Res.put, runUnits, M.bind_apply, install t tHeap tCells (runUnits_atZero pre atZero a), runUnits_append,
      ← runUnits_same (fuel + 5) sameMiddle]
    have between := frameUnits hq (fuel + 5) middle middleSafe t tAccess postHeap postCells
    rw [between.1]
    cases b : runUnits (fuel + 5) middle t with
    | ok _ u =>
      obtain ⟨uAccess, uHeap, uCells⟩ := Walk.after ⟨tAccess, tHeap, tCells⟩ (between.2 u b)
      simp only [Res.put, call u uHeap uCells]
      have pivot := unit_restore (n := fuel + 1) hq siteSafe uAccess postHeap postCells
      rw [pivot.1]
      cases c : runUnit (fuel + 1) site.env site.id site.stmt u with
      | ok f v =>
        have after := frameUnits hq (fuel + 5) tail tailSafe v (pivot.2 f v c) postHeap postCells
        change (runUnits (fuel + 5) tail' (v.put q postHeap postCells)).put q #[] #[] =
          (runUnits (fuel + 5) tail v).put q #[] #[]
        rw [← runUnits_same (fuel + 5) sameTail, after.1, Res.put_clear]
      | throw | unknown | fuel | violated => simp [Res.put, State.put_put]
    | throw | unknown | fuel | violated => simp [Res.put, State.put_put]
  | throw | unknown | fuel | violated => simp [Res.put, State.put_put]

private def pendingCell : Binding := ⟨none, false⟩

private def installedCell (q : Nat) : Binding := ⟨some (.obj ⟨q, 0⟩), false⟩

private def arrow (name : DisplayName) (body : Expr) : Func :=
  .mk name .arrow false [] [.ret body]

private def arrowObject (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", f.display.property)] }

private theorem installArrow {w : World} {s : State w} {id : Nat}
    (heapBounds : id + 1 < s.heap.size) (cellBounds : id + 1 < s.cells.size)
    (env : Env) (binding : Name) (name : DisplayName) (body : Expr)
    (owns : env.vars.lookup binding = some ⟨id + 1, 0⟩) (fuel : Nat) :
    runUnit (fuel + 5) env id (.decl .const binding (.func (arrow name body)))
        (s.put (id + 1) #[] #[pendingCell]) =
      .ok .normal (s.put (id + 1) #[arrowObject env (arrow name body)] #[installedCell (id + 1)] |> fun t =>
        { t with region := 0 }) := by
  have heapEmpty : (s.heap.set! (id + 1) #[])[id + 1]? = some #[] := by
    simp [heapBounds]
  have cellPending : (s.cells.set! (id + 1) #[pendingCell])[id + 1]? =
      some #[pendingCell] := by
    simp [cellBounds]
  have arrowIsNotNormal : (FuncKind.arrow == FuncKind.normal) = false := rfl
  simp only [runUnit, inRegion, modifyState, execStmt, evalExpr,
    makeFunc, arrow, Func.self, Func.kind, selfScope, initSelf, Pure.pure, bind, State.put, alloc,
    heapEmpty, Array.size_empty, Array.push_empty, ↓reduceIte, Bool.false_eq_true, arrowIsNotNormal,
    FuncKind.hasOwnPrototype, initVar, owns, setCell]
  simp only [Array.set!] at cellPending
  simp only [modify_eq_set! _ _ _ (#[] : Array Binding), Array.set!, Array.setIfInBounds_setIfInBounds,
    cellPending, Option.getD_some]
  rfl

private theorem runUnit_le {w : World} {n m : Nat} (le : n ≤ m) (unit : LinkedUnit) :
    M.le (runUnit n unit.env unit.id unit.stmt : M w Flow)
      (runUnit m unit.env unit.id unit.stmt) := by
  unfold runUnit inRegion
  exact M.le_bind (M.le_refl _) fun _ =>
    M.le_bind ((mono n m le).stmt _ _) fun f =>
      M.le_bind (M.le_refl _) fun _ => M.le_refl (pure f)

private theorem runWithPivotFuel_le {w : World} {regular pivot regular' pivot' : Nat}
    (regularLe : regular ≤ regular') (pivotLe : pivot ≤ pivot') (pre tail : List LinkedUnit)
    (site : LinkedUnit) :
    M.le (runWithPivotFuel regular pivot pre site tail : M w Unit)
      (runWithPivotFuel regular' pivot' pre site tail) := by
  exact M.le_bind (runUnits_le regularLe pre) fun _ =>
    M.le_bind (runUnit_le pivotLe site) fun _ => runUnits_le regularLe tail

private theorem runWithPivotFuel_same {w : World} (n : Nat) (pre tail : List LinkedUnit)
    (site : LinkedUnit) :
    (runWithPivotFuel n n pre site tail : M w Unit) = runUnits n (pre ++ site :: tail) := by
  obtain ⟨id, stmt, env⟩ := site
  rw [runUnits_append]
  rfl

/-- Comparing bounded computations with a four-step allowance at the
replacement site is sufficient for equality of their non-fuel results. -/
private theorem sameStoppedResult {w : World} {q : Nat} {s : State w}
    {pre tail units : List LinkedUnit} {site : LinkedUnit} {t : State w}
    (compare : ∀ fuel,
      (runUnits (fuel + 5) units t).put q #[] #[] =
        (runWithPivotFuel (fuel + 5) (fuel + 1) pre site tail s).put q #[] #[])
    (r : Res w Unit) (finite : r ≠ .fuel) :
    (∃ n, (runUnits n (pre ++ site :: tail) s).put q #[] #[] = r) ↔
      ∃ n, (runUnits n units t).put q #[] #[] = r := by
  constructor
  · rintro ⟨n, result⟩
    refine ⟨n + 5, ?_⟩
    rw [compare n]
    have le := runWithPivotFuel_le (w := w) (Nat.le_add_right n 5) (Nat.le_add_right n 1) pre tail site s
    rw [runWithPivotFuel_same] at le
    rcases le with noFuel | equal
    · exact False.elim (finite (result.symm.trans (by rw [noFuel]; rfl)))
    · rw [← equal]
      exact result
  · rintro ⟨n, result⟩
    have atLarger : (runUnits (n + 5) units t).put q #[] #[] = r := by
      rcases runUnits_le (W := w) (Nat.le_add_right n 5) units t with noFuel | equal
      · exact False.elim (finite (result.symm.trans (by rw [noFuel]; rfl)))
      · rwa [← equal]
    rw [compare n] at atLarger
    refine ⟨n + 5, ?_⟩
    have le := runWithPivotFuel_le (w := w) (Nat.le_refl (n + 5)) (show n + 1 ≤ n + 5 by omega) pre tail site s
    rw [runWithPivotFuel_same (n + 5)] at le
    rcases le with noFuel | equal
    · exact False.elim (finite (atLarger.symm.trans (by rw [noFuel]; rfl)))
    · rwa [← equal]

private structure Cut (id : Nat) (units : List LinkedUnit) where
  pre : List LinkedUnit
  focus : LinkedUnit
  tail : List LinkedUnit
  identified : focus.id = id
  order : units = pre ++ focus :: tail

private def cut (id : Nat) : (units : List LinkedUnit) → Option (Cut id units)
  | [] => none
  | unit :: units =>
    if eq : unit.id = id then
      some ⟨[], unit, units, eq, rfl⟩
    else do
      let next ← cut id units
      return ⟨unit :: next.pre, next.focus, next.tail, next.identified,
        congrArg (unit :: ·) next.order⟩

private def providerRows (unit : LinkedUnit) :
    Option (Σ row : Array Obj, PLift (∀ (w : World) (s : State w),
      unit.id + 1 < s.heap.size → unit.id + 1 < s.cells.size → s.region = 0 → ∀ fuel,
      runUnit (fuel + 5) unit.env unit.id unit.stmt (s.put (unit.id + 1) #[] #[pendingCell]) =
        .ok .normal (s.put (unit.id + 1) row #[installedCell (unit.id + 1)]))) :=
  match unit with
  | (id, .decl .const binding (.func (.mk name .arrow false [] [.ret body])), env) => do
    if owns : env.vars.lookup binding = some ⟨id + 1, 0⟩ then
      return ⟨#[arrowObject env (arrow name body)], ⟨fun w s heap cells atZero fuel => by
        have run := installArrow heap cells env binding name body owns fuel
        let output := s.put (id + 1) #[arrowObject env (arrow name body)] #[installedCell (id + 1)]
        have reset : { output with region := 0 } = output := by
          cases s
          simp only [output, State.put] at atZero ⊢
          cases atZero
          rfl
        change runUnit (fuel + 5) env id (.decl .const binding (.func (arrow name body)))
          (s.put (id + 1) #[] #[pendingCell]) = .ok .normal output
        exact run.trans (congrArg (Res.ok Flow.normal) reset)⟩⟩
    else none
  | _ => none

/-- The observable result discards the generated row, including on a throw
or model stop. Fuel exhaustion does not establish an outcome. -/
def EndsWithoutRow (w : World) (display : Display) (p : Program) (q : Nat) (r : Res w Unit) : Prop :=
  ∃ n, (runProgram w display n p).put q #[] #[] = r ∧ r ≠ .fuel

/-- Selected original modules must retain their public names and linked
live binding cells. The caller supplies the captured module paths, since
generated owners can themselves acquire new private exports. -/
def PreservesOriginalExports (source candidate : Program) (originalModules : List String) : Prop :=
  ∀ {w : World} {display : Display} (before : CheckedLink source w display)
    (after : CheckedLink candidate w display) (name : String), name ∈ originalModules →
      ∃ a b, EntryExports.resolve name before.linked = .ok a ∧
        EntryExports.resolve name after.linked = .ok b ∧ a.Perm b

/-- Unlike ordinary relocation, extraction leaves private storage in the
candidate. This is a projected guarantee and cannot justify a layout that
requires identical complete states. -/
structure CheckedInitializer (source candidate : Program) (originalModules : List String) (q : Nat) : Prop where
  sameEntryExports : SameExports source candidate
  originalExports : PreservesOriginalExports source candidate originalModules
  sourceRowEmpty : ∀ w display fuel,
    (runProgram w display fuel source).put q #[] #[] = runProgram w display fuel source
  /-- The source cannot hand out, throw, or reach the reserved helper row. -/
  sourceAccessible : ∀ w display fuel,
    (runProgram w display fuel source).Accessible [] (Outside q) (fun _ => True)
  ends : ∀ w display r, Ends w display source r ↔ EndsWithoutRow w display candidate q r

private def moduleExportsMatch (before after : List (Module × Env)) (name : String) : Bool :=
  match EntryExports.resolve name before, EntryExports.resolve name after with
  | .ok x, .ok y => decide (x.Perm y)
  | _, _ => false

private theorem checkedOriginalExports {source candidate : Program}
    (pair : CheckedProbePair source candidate) {originalModules : List String}
    (checked : originalModules.all (moduleExportsMatch pair.before.linked pair.after.linked) = true) :
    PreservesOriginalExports source candidate originalModules := by
  intro w display before after name mem
  have beforeEq := before.equation.symm.trans (pair.before.forWorld w display).equation
  have afterEq := after.equation.symm.trans (pair.after.forWorld w display).equation
  simp only [Res.ok.injEq, CheckedLink.forWorld] at beforeEq afterEq
  rw [beforeEq.1, afterEq.1]
  have matchCells := List.all_eq_true.mp checked name mem
  cases old : EntryExports.resolve name pair.before.linked <;>
    cases new : EntryExports.resolve name pair.after.linked <;>
      simp [moduleExportsMatch, old, new] at matchCells
  exact ⟨_, _, rfl, rfl, matchCells⟩

/-- Check both actual linker outputs. Use a reserved region present in both
states, then match every other statement at its original schedule position.
The helper must be private to the linked graph and evaluated before use. -/
def checkLinkedInitializer? {source candidate : Program}
    (pair : CheckedProbePair source candidate) (originalModules : List String) (providerId siteId : Nat) :
    Option (PLift (CheckedInitializer source candidate originalModules (providerId + 1))) := do
  let q := providerId + 1
  let provider ← cut providerId (unitsOf pair.after.linked)
  let site ← cut siteId (unitsOf pair.before.linked)
  let call ← cut siteId provider.tail
  let pre := site.pre.take provider.pre.length
  let middle := site.pre.drop provider.pre.length
  let ⟨samePre⟩ ← sameUnits? pre provider.pre
  let ⟨sameMiddle⟩ ← sameUnits? middle call.pre
  let ⟨sameTail⟩ ← sameUnits? site.tail call.tail
  let ⟨row, ⟨install⟩⟩ ← providerRows provider.focus
  let ⟨pivot⟩ ← checkUnitInRows? q row #[installedCell q] site.focus call.focus
  let ⟨⟨nonzero, access, safe⟩⟩ ← checkIsolated? pair.before.ready q
    (PreparedUnit.ofUnits (unitsOf pair.before.linked))
  let ⟨sourceEmpty⟩ ← StateMatch.probe (pair.before.ready.put q #[] #[]) pair.before.ready
  let ⟨ready⟩ ← StateMatch.probe pair.after.ready (pair.before.ready.put q #[] #[pendingCell])
  let ⟨exports⟩ ←
    if ok : originalModules.all (moduleExportsMatch pair.before.linked pair.after.linked) = true then
      some (⟨checkedOriginalExports pair ok⟩ : PLift (PreservesOriginalExports source candidate originalModules))
    else none
  if heap : q < pair.before.ready.heap.size then
    if cells : q < pair.before.ready.cells.size then
      if atZero : pair.before.ready.region = 0 then
        if sameExports : exportsMatchFrom pair.before pair.after = true then
          have safeSource : ∀ u ∈ unitsOf pair.before.linked, IsolatedUnit q u := by
            rw [← PreparedUnit.ofUnits_units (unitsOf pair.before.linked)]
            exact safe
          have sourceErased (w : World) (display : Display) (fuel : Nat) :
              (runProgram w display fuel source).put q #[] #[] = runProgram w display fuel source := by
            rw [run_after_link fuel (pair.before.forWorld w display)]
            have empty : (linkState w display pair.before.ready).put q #[] #[] =
                linkState w display pair.before.ready :=
              congrArg (linkState w display) sourceEmpty
            exact (frameUnits nonzero fuel _ safeSource _ (Access.linkState access) #[] #[]).1.symm.trans
              (congrArg (runUnits fuel (unitsOf pair.before.linked)) empty)
          have kept : KeptPivot pair.before.ready (unitsOf pair.before.linked) [] provider.focus
              (Outside q) := by
            refine ⟨access, ?_, ?_, ?_⟩
            · intro node outside
              simpa only [provider.identified, q] using (unprotected_away q _).region node outside
            · intro i
              exact (Ne.symm nonzero : 0 ≠ q)
            · intro unit mem
              obtain ⟨notInRow, captures⟩ := safeSource unit (by simpa using mem)
              refine ⟨?_, ?_, captures⟩
              · intro equal
                exact notInRow (by rw [equal, provider.identified])
              · intro a region
                have outside : a.region ≠ q := by rw [region]; exact notInRow
                exact ⟨outside, outside, fun h => h⟩
          have sourceAccessible (w : World) (display : Display) (fuel : Nat) :
              (runProgram w display fuel source).Accessible [] (Outside q) (fun _ => True) := by
            rw [run_after_link fuel (pair.before.forWorld w display)]
            let units := unitsOf pair.before.linked
            let ready := linkState w display pair.before.ready
            change (runUnits fuel units ready).Accessible [] (Outside q) (fun _ => True)
            have frame := kept.forWorld w display
            have mem : ∀ u ∈ units, u ∈ unitsOf pair.before.linked ++ [] := by simp [units]
            cases result : runUnits fuel units ready with
            | ok v t =>
              cases v
              exact ⟨trivial, (frame.prefix units mem ready t frame.access result).1⟩
            | throw v t =>
              obtain ⟨access', v'⟩ := frame.throw units mem ready t v frame.access result
              exact ⟨v', access'⟩
            | unknown why t => exact frame.stop units mem ready t why frame.access result
            | fuel | violated => trivial
          return ⟨{
            sameEntryExports := pair.sameExports sameExports
            originalExports := exports
            sourceRowEmpty := sourceErased
            sourceAccessible := sourceAccessible
            ends := by
              intro w display r
              simp only [Ends, EndsWithoutRow, run_after_link _ (pair.before.forWorld w display),
                run_after_link _ (pair.after.forWorld w display), CheckedLink.forWorld]
              have aligned : pre ++ middle = site.pre := by
                change site.pre.take provider.pre.length ++ site.pre.drop provider.pre.length = site.pre
                exact List.take_append_drop _ _
              have beforeSchedule :
                  unitsOf pair.before.linked = (pre ++ middle) ++ site.focus :: site.tail := by
                rw [aligned]
                exact site.order
              have afterSchedule : unitsOf pair.after.linked =
                  provider.pre ++ provider.focus :: (call.pre ++ call.focus :: call.tail) := by
                exact provider.order.trans (congrArg (fun rest => provider.pre ++ provider.focus :: rest) call.order)
              rw [beforeSchedule, afterSchedule]
              have ready' : linkState w display pair.after.ready =
                  (linkState w display pair.before.ready).put q #[] #[pendingCell] := by
                rw [ready]
                rfl
              rw [ready']
              have safe' : ∀ u ∈ pre ++ middle ++ site.focus :: site.tail, IsolatedUnit q u := by
                rw [← beforeSchedule, ← PreparedUnit.ofUnits_units (unitsOf pair.before.linked)]
                exact safe
              have compares := sameSiteSchedule nonzero (Access.linkState access)
                (s := linkState w display pair.before.ready)
                (provider := provider.focus) (site := site.focus) (site' := call.focus) heap cells atZero
                samePre sameMiddle sameTail safe' #[] row #[pendingCell] #[installedCell q]
                (by simpa only [provider.identified] using install w) (pivot w)
              have clearSource (fuel : Nat) :
                  (runUnits fuel ((pre ++ middle) ++ site.focus :: site.tail)
                      (linkState w display pair.before.ready)).put q #[] #[] =
                    runUnits fuel ((pre ++ middle) ++ site.focus :: site.tail)
                      (linkState w display pair.before.ready) := by
                simpa only [run_after_link fuel (pair.before.forWorld w display),
                  CheckedLink.forWorld, beforeSchedule] using sourceErased w display fuel
              constructor
              · rintro ⟨n, result, finite⟩
                have ⟨n', same⟩ := (sameStoppedResult compares r finite).mp ⟨n, (clearSource n).trans result⟩
                exact ⟨n', same, finite⟩
              · rintro ⟨n, result, finite⟩
                have ⟨n', same⟩ := (sameStoppedResult compares r finite).mpr ⟨n, result⟩
                exact ⟨n', (clearSource n').symm.trans same, finite⟩
          }⟩
  none

end CoreJS.InitializerCallBody
