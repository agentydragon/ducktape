module

public import EsmSplit.CoreJS.Interaction
public import EsmSplit.CoreJS.ThrowEquivalent

@[expose] public section

namespace CoreJS

open LinkedBehavior LinkedBehavior.JobObservation

/-- A common closed envelope. Only the source needs a closure proof:
matching contents imply the same outgoing edges on the other side.
Clients add their global objects, public cells and request roots to A. -/
structure VisibleFrame {W : World} (A : HeapNode → Prop) (s t : State W) : Prop where
  world : s.world = t.world
  out : s.out = t.out
  jobs : s.jobs = t.jobs
  microtaskErrors : s.microtaskErrors = t.microtaskErrors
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
    h.world ▸ h.handed, h.jobs ▸ h.queued, h.microtaskErrors ▸ h.errors, ?_,
    fun a ha => (h.objs a ha).symm, fun a ha => (h.cells a ha).symm⟩
  intro x y hx e
  apply h.closed x y hx
  cases e with
  | obj found mem => exact .obj ((h.objs _ hx).trans found) mem
  | cell found mem => exact .cell ((h.cells _ hx).trans found) mem

theorem exposed (h : VisibleFrame A s t) (hv : SafeVal A v) {node : HeapNode}
    (e : Exposed s v node) : Exposed t v node := by
  induction e with
  | handed mem => exact .handed (h.world ▸ mem)
  | thrown mem => exact .thrown mem
  | edge prev e ih => exact .edge ih (h.edge (prev.envelope h.access hv) e)

theorem retained (h : VisibleFrame A s t) {node : HeapNode} (e : Retained s node) :
    A node ∧ Retained t node := by
  induction e with
  | root job mem => exact ⟨h.queued _ job _ mem, .root (h.jobs ▸ job) mem⟩
  | edge _ e ih => exact ⟨h.closed _ _ ih.1 e, .edge ih.2 (h.edge ih.1 e)⟩

theorem contents (h : VisibleFrame A s t) {node : HeapNode} (hn : A node) :
    content s node = content t node := by
  cases node with
  | obj a => simp only [content, h.objs a hn]
  | cell a => simp only [content, h.cells a hn]

theorem snapshot_eq (h : VisibleFrame A s t) (hv : SafeVal A v) :
    snapshot s v = snapshot t v := by
  simp only [snapshot, Snapshot.mk.injEq]
  refine ⟨h.out, h.world, ?_, h.jobs, ?_⟩
  · funext node
    by_cases e : Exposed s v node
    · rw [View, View, ite_eq_left e, ite_eq_left (h.exposed hv e)]
      exact h.contents (e.envelope h.access hv)
    · rw [View, View, ite_eq_right e, ite_eq_right (mt (h.symm.exposed hv) e)]
  · funext node
    by_cases e : Retained s node
    · rw [retainedView, retainedView, ite_eq_left e, ite_eq_left (h.retained e).2]
      exact h.contents (h.retained e).1
    · have absent : ¬ Retained t node := fun r => e (h.symm.retained r).2
      rw [retainedView, retainedView, ite_eq_right e, ite_eq_right absent]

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
  refine ⟨h.world, h.out, h.jobs, h.microtaskErrors, h.handed, h.queued, h.errors,
    (h.access.assign a v hv).closed, h.objs, fun c hc => ?_⟩
  by_cases eq : c = a
  · subst c
    rw [State.cellAt_assign_self, State.cellAt_assign_self, h.cells a hc]
  · rw [State.cellAt_assign_other _ _ _ _ eq, State.cellAt_assign_other _ _ _ _ eq, h.cells c hc]

end VisibleFrame

end CoreJS

end
