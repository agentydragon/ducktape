module

public import EsmSplit.CoreJS.Footprint.HeapAccess
public import EsmSplit.CoreJS.Observation.Interaction
public import EsmSplit.CoreJS.RealmClosure

@[expose] public section

namespace CoreJS

open LinkedBehavior LinkedBehavior.JobObservation

/-- The table is a variable so the kernel never evaluates `builtins`. -/
private theorem table_access {W : World} {s : State W} {table : Array Obj} (heap : s.heap[0]? = some table)
    (shut : ∀ o ∈ table, ∀ node ∈ o.nodes, node.addr.region = 0)
    (cells : s.cells[0]? = some #[]) (handed : s.world.handed = #[]) :
    Access [] (fun node => node.addr.region = 0) s := by
  refine ⟨by simp [handed], by simp, fun a b zero edge => ?_⟩
  cases edge with
  | @obj a o _ found mem =>
    change a.region = 0 at zero
    rw [State.objAt, zero, heap] at found
    exact shut _ (Array.mem_of_getElem? found) _ mem
  | @cell a _ _ found _ =>
    change a.region = 0 at zero
    simp [State.cellAt, zero, cells] at found

/-- An unmodified realm is a closed envelope when nothing was handed over. -/
theorem realm_access {W : World} {s : State W} (heap : s.heap[0]? = some builtins)
    (cells : s.cells[0]? = some #[]) (handed : s.world.handed = #[]) :
    Access [] (fun node => node.addr.region = 0) s :=
  table_access heap builtins_closed cells handed

/-- Two states with the same visible store expose the same heap. The queue
is a separate observation. -/
theorem view_congr {W : World} {A : HeapNode → Prop} {s t : State W} {v : Val}
    (access : Access [] A s) (realm : ∀ node : HeapNode, node.addr.region = 0 → A node) (value : SafeVal A v)
    (handed : s.world.handed = t.world.handed) (same : ∀ node, A node → content s node = content t node) :
    View s v = View t v := by
  have transfer {s t : State W} {x y} (eq : content s x = content t x) (e : Edge s x y) : Edge t x y := by
    cases e with
    | obj found mem =>
      rw [content, content, found] at eq
      obtain ⟨_, found, same⟩ := Option.map_eq_some_iff.mp eq.symm
      exact .obj (Sum.inl.inj same ▸ found) mem
    | cell found mem =>
      rw [content, content, found] at eq
      obtain ⟨_, found, same⟩ := Option.map_eq_some_iff.mp eq.symm
      exact .cell (Sum.inr.inj same ▸ found) mem
  have edge {x y} (hx : A x) : Edge s x y ↔ Edge t x y :=
    ⟨transfer (same x hx), transfer (same x hx).symm⟩
  have forward {node} (e : Exposed s v node) : Exposed t v node := by
    induction e with
    | realm zero => exact .realm zero
    | handed mem => exact .handed (handed ▸ mem)
    | thrown mem => exact .thrown mem
    | edge prev e ih => exact .edge ih ((edge (prev.envelope access realm value)).mp e)
  have back {node} (e : Exposed t v node) : Exposed s v node := by
    induction e with
    | realm zero => exact .realm zero
    | handed mem => exact .handed (handed ▸ mem)
    | thrown mem => exact .thrown mem
    | edge _ e ih => exact .edge ih ((edge (ih.envelope access realm value)).mpr e)
  funext node
  by_cases e : Exposed s v node
  · rw [View, View, ite_eq_left e, ite_eq_left (forward e)]
    exact same node (e.envelope access realm value)
  · rw [View, View, ite_eq_right e, ite_eq_right (mt back e)]

/-- A common closed envelope. Only the source needs a closure proof:
matching contents imply the same outgoing edges on the other side.
The realm is always a root. Clients add their public cells and request roots to A. -/
structure VisibleFrame {W : World} (A : HeapNode → Prop) (s t : State W) : Prop where
  world : s.world = t.world
  out : s.out = t.out
  jobs : s.jobs = t.jobs
  microtaskErrors : s.microtaskErrors = t.microtaskErrors
  realm : ∀ node : HeapNode, node.addr.region = 0 → A node
  handed : ∀ a ∈ s.world.handed, A (.obj a)
  queued : ∀ job ∈ s.jobs, ∀ node ∈ job.nodes, A node
  errors : ∀ v ∈ s.microtaskErrors, SafeVal A v
  closed : ∀ a b, A a → Edge s a b → A b
  objs : ∀ a, A (.obj a) → s.objAt a = t.objAt a
  cells : ∀ a, A (.cell a) → s.cellAt a = t.cellAt a

namespace VisibleFrame

variable {W : World} {A : HeapNode → Prop} {s t : State W} {v : Val} {a : Addr}

theorem access (h : VisibleFrame A s t) : Access [] A s :=
  ⟨h.handed, by simp, h.closed⟩

theorem edge (h : VisibleFrame A s t) {x y : HeapNode} (hx : A x) (e : Edge s x y) :
    Edge t x y := by
  cases e with
  | obj found mem => exact .obj ((h.objs _ hx).symm.trans found) mem
  | cell found mem => exact .cell ((h.cells _ hx).symm.trans found) mem

theorem symm (h : VisibleFrame A s t) : VisibleFrame A t s := by
  refine ⟨h.world.symm, h.out.symm, h.jobs.symm, h.microtaskErrors.symm,
    h.realm, h.world ▸ h.handed, h.jobs ▸ h.queued, h.microtaskErrors ▸ h.errors, ?_,
    fun a ha => (h.objs a ha).symm, fun a ha => (h.cells a ha).symm⟩
  intro x y hx e
  apply h.closed x y hx
  cases e with
  | obj found mem => exact .obj ((h.objs _ hx).trans found) mem
  | cell found mem => exact .cell ((h.cells _ hx).trans found) mem

theorem retained (h : VisibleFrame A s t) {node : HeapNode} (e : Retained s node) :
    A node ∧ Retained t node :=
  ⟨e.envelope h.queued h.closed, e.transport h.jobs h.queued h.closed h.edge⟩

theorem contents (h : VisibleFrame A s t) {node : HeapNode} (hn : A node) :
    content s node = content t node := by
  cases node with
  | obj a => simp only [content, h.objs a hn]
  | cell a => simp only [content, h.cells a hn]

theorem snapshot_eq (h : VisibleFrame A s t) (hv : SafeVal A v) :
    snapshot s v = snapshot t v := by
  simp only [snapshot, Snapshot.mk.injEq]
  refine ⟨h.out, h.world, ?_, h.jobs, ?_⟩
  · exact view_congr h.access h.realm hv (by rw [h.world]) fun _ => h.contents
  · exact retainedView_congr (fun _ => ⟨fun e => (h.retained e).2, fun e => (h.symm.retained e).2⟩)
      (fun _ e => h.contents (h.retained e).1)

theorem visible (h : VisibleFrame A s t) {roots : List Val}
    (safe : ∀ v ∈ roots, SafeVal A v) : Interaction.Visible roots s t :=
  ⟨h.microtaskErrors, h.snapshot_eq (by simp [SafeVal, Val.nodes]),
    fun _ hv => h.snapshot_eq (safe _ hv), fun _ hv => h.snapshot_eq (h.errors _ hv)⟩

theorem readCell (h : VisibleFrame A s t) (ha : A (.cell a))
    (left : CoreJS.readCell a s = .ok v s) :
    CoreJS.readCell a t = .ok v t ∧ SafeVal A v := by
  cases found : s.cellAt a with
  | none => simp [CoreJS.readCell, M.bind_apply, getState, found, throwErr, throwVal] at left
  | some b =>
    obtain ⟨_ | value, mutableFlag⟩ := b
    · simp [CoreJS.readCell, M.bind_apply, getState, found, throwErr, throwVal] at left
    · simp [CoreJS.readCell, M.bind_apply, getState, found, pure] at left
      subst value
      exact ⟨by simp [CoreJS.readCell, M.bind_apply, getState, ← h.cells a ha, found, pure],
        h.access.value ha found rfl⟩

theorem assign (h : VisibleFrame A s t) (a : Addr) (hv : SafeVal A v) :
    VisibleFrame A (s.assign a v) (t.assign a v) := by
  refine ⟨h.world, h.out, h.jobs, h.microtaskErrors, h.realm, h.handed, h.queued, h.errors,
    (h.access.assign a v hv).closed, h.objs, fun c hc => ?_⟩
  by_cases eq : c = a
  · subst c
    rw [State.cellAt_assign_self, State.cellAt_assign_self, h.cells a hc]
  · rw [State.cellAt_assign_other _ _ _ _ eq, State.cellAt_assign_other _ _ _ _ eq, h.cells c hc]

end VisibleFrame

end CoreJS

end
