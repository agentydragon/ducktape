module

public import Checker.Host.Footprint
public import Checker.Machine.Unreached
import Checker.Host.Preservation

public section

/-! Two orders of the same statements, run side by side.

A statement the checker cannot follow may call the host, throw or stop. It sees
only the regions it can reach. If both runs agree on those regions when they
meet at it, it does the same thing in both, and they agree on them afterwards.
Each run keeps its own content everywhere else.

`Walk` applies this to two whole lists. Each side follows its own statements
through their summaries, and the sides meet at every statement without one.
Nothing here depends on the form of a statement or on how one order is turned
into the other. -/

namespace Debundle.Checker.TwoRuns

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily Footprint
open HostRotation MachineUnreached

variable {w w' : World} {α : Type} {visible : Nat → Prop} {u : LinkedUnit}

/-! ## States that differ in hidden regions -/

/-- Both states hold the same objects and bindings in region `r`. -/
@[expose] def SameRow (r : Nat) (s : State w) (t : State w') : Prop :=
  s.heap[r]? = t.heap[r]? ∧ s.cells[r]? = t.cells[r]?

theorem SameRow.edge {x y : HeapNode} {s : State w} {t : State w'} (h : SameRow x.addr.region s t)
    (edge : Edge s x y) : Edge t x y := by
  cases edge with
  | @obj a o _ found mem => exact .obj (a := a) ((congrArg (·.bind (·[a.index]?)) h.1).symm.trans found) mem
  | @cell a b _ found mem => exact .cell (a := a) ((congrArg (·.bind (·[a.index]?)) h.2).symm.trans found) mem

theorem SameRow.symm {r : Nat} {s : State w} {t : State w'} (h : SameRow r s t) : SameRow r t s :=
  ⟨h.1.symm, h.2.symm⟩

/-- The states differ at most in the content of hidden regions. -/
structure Near (visible : Nat → Prop) (s t : State w) : Prop where
  rows : ∀ r, visible r → SameRow r s t
  sizes : s.heap.size = t.heap.size ∧ s.cells.size = t.cells.size
  rest : t = { s with heap := t.heap, cells := t.cells }

/-- Copy the listed regions of `t` into `s`. -/
private def copy (t : State w) (rs : List Nat) (s : State w) : State w :=
  rs.foldl (fun s r => s.put r (t.heap[r]?.getD #[]) (t.cells[r]?.getD #[])) s

private theorem copy_rows (t : State w) (rs : List Nat) (s : State w) (j : Nat) :
    (copy t rs s).heap[j]? = (if j ∈ rs ∧ j < s.heap.size then some (t.heap[j]?.getD #[]) else s.heap[j]?) ∧
    (copy t rs s).cells[j]? = (if j ∈ rs ∧ j < s.cells.size then some (t.cells[j]?.getD #[]) else s.cells[j]?) := by
  induction rs generalizing s with
  | nil => simp [copy]
  | cons r rs ih =>
    obtain ⟨heap, cells⟩ := ih (s.put r (t.heap[r]?.getD #[]) (t.cells[r]?.getD #[]))
    have size {β : Type} (xs : Array β) (d : β) : (xs.set! r d).size = xs.size := by simp [Array.set!]
    constructor
    · refine heap.trans ?_
      simp only [State.put, size, set!_getElem?, List.mem_cons]
      by_cases at_r : r = j
      · subst at_r
        by_cases later : r ∈ rs <;> by_cases inside : r < s.heap.size <;> simp [later, inside]
      · simp only [at_r, Ne.symm at_r, false_or, ↓reduceIte]
    · refine cells.trans ?_
      simp only [State.put, size, set!_getElem?, List.mem_cons]
      by_cases at_r : r = j
      · subst at_r
        by_cases later : r ∈ rs <;> by_cases inside : r < s.cells.size <;> simp [later, inside]
      · simp only [at_r, Ne.symm at_r, false_or, ↓reduceIte]

private theorem copy_rest (t : State w) (rs : List Nat) (s : State w) :
    copy t rs s = { s with heap := (copy t rs s).heap, cells := (copy t rs s).cells } := by
  induction rs generalizing s with
  | nil => rfl
  | cons r rs ih => exact (ih _).trans rfl

private theorem copy_size (t : State w) (rs : List Nat) (s : State w) :
    (copy t rs s).heap.size = s.heap.size ∧ (copy t rs s).cells.size = s.cells.size := by
  induction rs generalizing s with
  | nil => exact ⟨rfl, rfl⟩
  | cons r rs ih =>
    obtain ⟨heap, cells⟩ := ih (s.put r (t.heap[r]?.getD #[]) (t.cells[r]?.getD #[]))
    exact ⟨heap.trans (by simp [State.put, Array.set!]), cells.trans (by simp [State.put, Array.set!])⟩

/-- Only finitely many regions exist, so copying the hidden ones is enough. -/
private theorem Near.copied {s t : State w} (h : Near visible s t) :
    ∃ rs : List Nat, (∀ r ∈ rs, ¬ visible r) ∧ t = copy t rs s := by
  classical
  refine ⟨(List.range (max s.heap.size s.cells.size)).filter (fun r => ¬ visible r),
    fun r mem => by simpa using (List.mem_filter.mp mem).2, ?_⟩
  rw [copy_rest]
  have rows := copy_rows t ((List.range (max s.heap.size s.cells.size)).filter (fun r => ¬ visible r)) s
  have pick {β : Type} (xs ys : Array (Array β)) (j : Nat) (size : xs.size = ys.size)
      (le : xs.size ≤ max s.heap.size s.cells.size) (same : visible j → xs[j]? = ys[j]?) :
      ys[j]? = if j ∈ (List.range (max s.heap.size s.cells.size)).filter (fun r => ¬ visible r) ∧ j < xs.size
        then some (ys[j]?.getD #[]) else xs[j]? := by
    by_cases seen : visible j
    · simp [seen, same]
    · by_cases inside : j < xs.size
      · have bound : j < max s.heap.size s.cells.size := Nat.lt_of_lt_of_le inside le
        have there : j < ys.size := size ▸ inside
        simp only [List.mem_filter, List.mem_range, bound, seen, inside, not_false_eq_true, decide_true, and_self,
          ↓reduceIte, Array.getElem?_eq_getElem there, Option.getD_some]
      · have there : ¬ j < ys.size := size ▸ inside
        simp [inside, there]
  have heap : (copy t ((List.range (max s.heap.size s.cells.size)).filter (fun r => ¬ visible r)) s).heap = t.heap :=
    Array.ext_getElem? fun j => (rows j).1.trans (pick _ _ j h.sizes.1 (Nat.le_max_left _ _) fun v => (h.rows j v).1).symm
  have cells : (copy t ((List.range (max s.heap.size s.cells.size)).filter (fun r => ¬ visible r)) s).cells = t.cells :=
    Array.ext_getElem? fun j => (rows j).2.trans (pick _ _ j h.sizes.2 (Nat.le_max_right _ _) fun v => (h.rows j v).2).symm
  rw [heap, cells]
  exact h.rest

private theorem near_copy {rs : List Nat} (hidden : ∀ r ∈ rs, ¬ visible r) (t s : State w) :
    Near visible s (copy t rs s) := by
  refine ⟨fun r seen => ?_, ⟨(copy_size t rs s).1.symm, (copy_size t rs s).2.symm⟩, copy_rest t rs s⟩
  have out : ¬ r ∈ rs := fun mem => hidden r mem seen
  obtain ⟨heap, cells⟩ := copy_rows t rs s r
  exact ⟨by simp [heap, out], by simp [cells, out]⟩

/-! ## Meeting at a statement -/

/-- Copy regions in every outcome that has a state. -/
private def copyRes (t : State w) (rs : List Nat) : Res w α → Res w α
  | .ok a s => .ok a (copy t rs s)
  | .throw v s => .throw v (copy t rs s)
  | .unknown why s => .unknown why (copy t rs s)
  | .fuel => .fuel
  | .violated p => .violated p

private theorem copy_access {rs : List Nat} (hidden : ∀ r ∈ rs, ¬ visible r) (t : State w) {s : State w}
    (access : Access [] (Reached visible) s) : Access [] (Reached visible) (copy t rs s) := by
  induction rs generalizing s with
  | nil => exact access
  | cons r rs ih =>
    exact ih (fun q mem => hidden q (.tail _ mem)) (access.put (away (hidden r (.head _))) _ _)

/-- A computation that neither reads nor changes the copied regions runs the
same with and without the copies. -/
private theorem copy_through {P : α → Prop} {m : M w α} {rs : List Nat} (hidden : ∀ r ∈ rs, ¬ visible r)
    (frame : ∀ r, ¬ visible r → ReachFrame visible r (fun _ => False) [] (Reached visible) P m)
    (t : State w) {s : State w} (runs : ∀ r, ¬ visible r → Runs visible r s.region)
    (access : Access [] (Reached visible) s) : m (copy t rs s) = copyRes t rs (m s) := by
  induction rs generalizing s with
  | nil => cases h : m s <;> exact h
  | cons r rs ih =>
    have here := hidden r (.head _)
    have first := (frame r here).replace s (t.heap[r]?.getD #[]) (t.cells[r]?.getD #[]) access (runs r here)
    refine (ih (fun q mem => hidden q (.tail _ mem)) runs
      (s := s.put r (t.heap[r]?.getD #[]) (t.cells[r]?.getD #[])) (access.put (away here) _ _)).trans ?_
    rw [first]
    cases m s <;> rfl

/-- A statement that completes leaves region zero current. -/
private def leave : Res w α → Res w α
  | .ok a t => .ok a { t with region := 0 }
  | r => r

/-- What two states share once a statement has run from both: everything an
observer of the visible regions can see. -/
theorem Near.frame {s t : State w} (near : Near visible s t) (realm : visible 0)
    (access : Access [] (Reached visible) s) (roots : CheckpointRoots (Reached visible) s) :
    VisibleFrame (Reached visible) s t := by
  have rest := near.rest
  have world : s.world = t.world := by rw [rest]
  have out : s.out = t.out := by rw [rest]
  have jobs : s.jobs = t.jobs := by rw [rest]
  have errors : s.microtaskErrors = t.microtaskErrors := by rw [rest]
  refine ⟨world, out, jobs, errors, fun node zero => ?_, access.handed, roots.queued, roots.errors,
    access.closed, fun a seen => ?_, fun a seen => ?_⟩
  · change visible node.addr.region
    exact zero ▸ realm
  · simp only [State.objAt, (near.rows a.region seen).1]
  · simp only [State.cellAt, (near.rows a.region seen).2]

/-- Both runs at the same point: they agree on the visible regions, which are
closed under references, and `a` and `b` describe their hidden regions. -/
structure Meeting (visible : Nat → Prop) (a b : State World.probe) (s t : State w) : Prop where
  near : Near visible s t
  some_hidden : ∃ r, ¬ visible r
  root : s.region = 0
  access : Access [] (Reached visible) s
  roots : CheckpointRoots (Reached visible) s
  left : ∀ r, ¬ visible r → SameRow r s a
  right : ∀ r, ¬ visible r → SameRow r t b

private theorem row_kept {r : Nat} {R : Addr → Prop} {s t : State w} (h : Preserves r R s t) : SameRow r t s :=
  ⟨h.heap, h.cells⟩

/-- The main step. A statement that reaches only visible regions ends the same
way in both runs. If it returns, the runs still agree on those regions, and
each has kept its hidden ones. If it throws or stops, nothing visible differs. -/
theorem Meeting.unknown (c : Covers visible u) {a b : State World.probe} {s t : State w}
    (h : Meeting visible a b s t) (n : Nat) (us vs : List LinkedUnit)
    (rest : ∀ s' t' : State w, Meeting visible a b s' t' →
      SameAt (Machine.runUnits (n+2) us s') (Machine.runUnits (n+2) vs t')) :
    SameAt (Machine.runUnits (n+2) (u :: us) s) (Machine.runUnits (n+2) (u :: vs) t) := by
  obtain ⟨rs, hidden, copied⟩ := h.near.copied
  let m : M w Flow := Machine.execStmt (n+2) u.env u.stmt
  let s₁ : State w := { s with region := u.id+1 }
  let t₁ : State w := { t with region := u.id+1 }
  have access₁ : Access [] (Reached visible) s₁ := h.access.withRegion _
  have runs₁ : ∀ r, ¬ visible r → Runs visible r s₁.region := fun r out => c.runs out
  have start : t₁ = copy t rs s₁ := by
    have lift : ∀ (rs : List Nat) (z : State w),
        copy t rs { z with region := u.id+1 } = { copy t rs z with region := u.id+1 } := by
      intro rs
      induction rs with
      | nil => exact fun _ => rfl
      | cons r rs ih => exact fun z => ih (z.put r _ _)
    change { t with region := u.id+1 } = _
    rw [lift, ← copied]
  have frame := fun r out => c.frame (r := r) out n w
  have moved : m t₁ = copyRes t rs (m s₁) := by
    rw [start]; exact copy_through hidden frame t runs₁ access₁
  have access_t : Access [] (Reached visible) t₁ := start ▸ copy_access hidden t access₁
  have keptL := fun r out => (frame r out).preserves s₁ access₁ (runs₁ r out)
  have keptR := fun r out => (frame r out).preserves t₁ access_t (c.runs out)
  obtain ⟨r₀, out₀⟩ := h.some_hidden
  have graph := (frame r₀ out₀).accessible s₁ access₁ (runs₁ r₀ out₀)
  have kept := (frame r₀ out₀).checkpoint s₁ access₁ (runs₁ r₀ out₀) ⟨h.roots.queued, h.roots.errors⟩
  change (m s₁).Accessible _ _ _ at graph
  change (m s₁).StateOutcome _ at kept
  change ∀ r, ¬ visible r → (m s₁).Preserves r _ s₁ at keptL
  change ∀ r, ¬ visible r → (m t₁).Preserves r _ t₁ at keptR
  have finish (z : State w) : HostRotation.step (n+2) u z = leave (m { z with region := u.id+1 }) := by
    rw [HostRotation.step, inRegion_result]
    change _ = leave (Machine.execStmt (n+2) u.env u.stmt { z with region := u.id+1 })
    cases (Machine.execStmt (n+2) u.env u.stmt : M w Flow) { z with region := u.id+1 } <;> rfl
  rw [HostRotation.cons, HostRotation.cons, M.bind_apply, M.bind_apply, finish s, finish t]
  change SameAt ((leave (m s₁)).bindM fun _ => Machine.runUnits (n+2) us)
    ((leave (m t₁)).bindM fun _ => Machine.runUnits (n+2) vs)
  rw [moved] at keptR ⊢
  cases ran : m s₁ with
  | ok f z =>
    rw [ran] at graph kept keptL keptR
    have kept : CheckpointRoots (Reached visible) z := kept
    have near := near_copy hidden t z
    refine rest _ _ ⟨⟨near.rows, near.sizes, ?_⟩, h.some_hidden, rfl, graph.2.withRegion 0,
      ⟨kept.queued, kept.errors⟩, fun r out => ?_, fun r out => ?_⟩
    · exact congrArg (fun y : State w => { y with region := 0 }) near.rest
    · have row := row_kept (keptL r out)
      exact ⟨row.1.trans (h.left r out).1, row.2.trans (h.left r out).2⟩
    · have row := row_kept (keptR r out)
      exact ⟨row.1.trans (h.right r out).1, row.2.trans (h.right r out).2⟩
  | throw v z =>
    rw [ran] at graph kept
    exact .ofThrow ⟨_, (near_copy hidden t z).frame c.realm graph.2 kept, graph.1⟩
  | unknown why z =>
    rw [ran] at graph kept
    have same := ((near_copy hidden t z).frame c.realm graph kept).snapshot_eq
      (show SafeVal (Reached visible) .undef by simp [SafeVal, Val.nodes])
    exact ⟨fun _ => by simp [leave, copyRes, Res.bindM],
      fun _ _ => by simp only [leave, copyRes, Observes, Res.bindM, same]⟩
  | fuel | violated => exact .refl _

/-! ## Known statements -/

/-- An edit's effect on one region depends on that region alone. -/
private theorem edit_row (e : Edit) {r : Nat} {s : State w} {t : State w'} (h : SameRow r s t) :
    SameRow r (e.run s) (e.run t) := by
  obtain ⟨heap, cells⟩ := h
  cases e <;> constructor <;>
    simp only [Edit.run, State.assign, Array.getElem?_modify, heap, cells]

private theorem edit_other (e : Edit) {r : Nat} (ne : editRegion e ≠ r) (s : State w) : SameRow r (e.run s) s := by
  cases e <;> constructor <;>
    simp only [editRegion] at ne <;> simp [Edit.run, State.assign, Array.getElem?_modify, ne]

private theorem runAll_row (es : List Edit) {r : Nat} {s : State w} {t : State w'} (h : SameRow r s t) :
    SameRow r (runAll es s) (runAll es t) := by
  induction es generalizing s t with
  | nil => exact h
  | cons e es ih => exact ih (edit_row e h)

private theorem runAll_other {es : List Edit} {r : Nat} (ne : ∀ e ∈ es, editRegion e ≠ r) (s : State w) :
    SameRow r (runAll es s) s := by
  induction es generalizing s with
  | nil => exact ⟨rfl, rfl⟩
  | cons e es ih =>
    obtain ⟨heap, cells⟩ := ih (fun e mem => ne e (.tail _ mem)) (e.run s)
    obtain ⟨heap', cells'⟩ := edit_other e (ne e (.head _)) s
    exact ⟨heap.trans heap', cells.trans cells'⟩

private theorem runAll_frame (es : List Edit) (s : State w) :
    (runAll es s).heap.size = s.heap.size ∧ (runAll es s).cells.size = s.cells.size ∧
      runAll es s = { s with heap := (runAll es s).heap, cells := (runAll es s).cells } := by
  induction es generalizing s with
  | nil => exact ⟨rfl, rfl, rfl⟩
  | cons e es ih =>
    obtain ⟨heap, cells, eq⟩ := ih (e.run s)
    refine ⟨heap.trans ?_, cells.trans ?_, eq.trans ?_⟩
    · cases e <;> simp [Edit.run, State.assign]
    · cases e <;> simp [Edit.run, State.assign]
    · cases e <;> rfl

/-- The points lie in hidden regions, and none asks the host. -/
@[expose] def Hidden (visible : Nat → Prop) (ps : List Point) : Prop :=
  ∀ p ∈ ps, ∃ r, pointRegion? p = some r ∧ ¬ visible r

private theorem alike_of_rows {ps : List Point} (inside : Hidden visible ps) {a : State w'} {s : State w}
    (rows : ∀ r, ¬ visible r → SameRow r s a) : Alike ps a s := by
  intro p mem
  obtain ⟨r, at_r, out⟩ := inside p mem
  obtain ⟨heap, cells⟩ := rows r out
  cases p <;> cases at_r <;> simp only [Point.view, State.cellAt, State.objAt, heap, cells]

/-- A known statement that touches hidden regions only: it needs nothing
visible, writes nothing visible and runs to its end. -/
structure Private (visible : Nat → Prop) (a : State World.probe) (u : LinkedUnit) where
  row : Completes a u
  needs : Hidden visible row.summary.needs
  edits : ∀ e ∈ row.summary.edits, ¬ visible (editRegion e)

@[expose] def Private.next {a : State World.probe} (p : Private visible a u) : State World.probe :=
  runAll p.row.summary.edits a

private theorem Private.run {a : State World.probe} (p : Private visible a u) {s : State w}
    (rows : ∀ r, ¬ visible r → SameRow r s a) (root : s.region = 0) {n : Nat}
    (enough : p.row.summary.threshold ≤ n) (us : List LinkedUnit) :
    Machine.runUnits n (u :: us) s = Machine.runUnits n us (runAll p.row.summary.edits s) := by
  have alike := alike_of_rows p.needs rows
  have normal : p.row.summary.throws = false := by
    have := p.row.normal
    unfold Summary.throws
    cases exit : p.row.summary.exit <;> simp_all
  have host : Answered p.row.summary.needs s := fun ref value mem => by
    obtain ⟨r, at_r, _⟩ := p.needs _ mem
    cases at_r
  rw [p.row.summary.runUnits normal alike.agree host, ite_eq_right (Nat.not_lt.mpr enough), fillAll_same]
  have same : ({ runAll p.row.summary.edits s with region := 0 } : State w) = runAll p.row.summary.edits s := by
    rw [← runAll_setRegion]
    cases s; cases root; rfl
  rw [same]

private theorem Meeting.left_known {a b : State World.probe} {s t : State w} (h : Meeting visible a b s t)
    (p : Private visible a u) : Meeting visible p.next b (runAll p.row.summary.edits s) t := by
  obtain ⟨heap, cells, eq⟩ := runAll_frame p.row.summary.edits s
  have other {r : Nat} (seen : visible r) : SameRow r (runAll p.row.summary.edits s) s :=
    runAll_other (fun e mem same => p.edits e mem (same ▸ seen)) s
  refine ⟨⟨fun r seen => ?_, ⟨heap.trans h.near.sizes.1, cells.trans h.near.sizes.2⟩, ?_⟩, h.some_hidden,
    by rw [eq]; exact h.root, ?_, ?_, fun r out => runAll_row _ (h.left r out), h.right⟩
  · exact ⟨(other seen).1.trans (h.near.rows r seen).1, (other seen).2.trans (h.near.rows r seen).2⟩
  · rw [h.near.rest, eq]
  · refine ⟨by rw [eq]; exact h.access.handed, by simp, fun x y seen edge =>
      h.access.closed x y seen ((other seen).edge edge)⟩
  · exact ⟨by rw [eq]; exact h.roots.queued, by rw [eq]; exact h.roots.errors⟩

private theorem Meeting.right_known {a b : State World.probe} {s t : State w} (h : Meeting visible a b s t)
    (p : Private visible b u) : Meeting visible a p.next s (runAll p.row.summary.edits t) := by
  obtain ⟨heap, cells, eq⟩ := runAll_frame p.row.summary.edits t
  have other {r : Nat} (seen : visible r) : SameRow r (runAll p.row.summary.edits t) t :=
    runAll_other (fun e mem same => p.edits e mem (same ▸ seen)) t
  refine ⟨⟨fun r seen => ?_, ⟨h.near.sizes.1.trans heap.symm, h.near.sizes.2.trans cells.symm⟩, ?_⟩, h.some_hidden,
    h.root, h.access, h.roots, h.left, fun r out => runAll_row _ (h.right r out)⟩
  · exact ⟨(h.near.rows r seen).1.trans (other seen).1.symm, (h.near.rows r seen).2.trans (other seen).2.symm⟩
  · rw [eq, h.near.rest]

/-! ## Whole lists -/

/-- Two orders walked side by side. `a` and `b` hold what each side knows about
the regions that no unknown statement has been able to reach. `bound` is a step
budget that covers every known statement. -/
inductive Walk (bound : Nat) : (visible : Nat → Prop) → (a b : State World.probe) → (us vs : List LinkedUnit) → Prop
  /-- Both sides are finished and hold the same hidden content. -/
  | done {visible a b} (same : ∀ r, ¬ visible r → SameRow r a b) : Walk bound visible a b [] []
  /-- Both sides reach the same statement next, and it sees only visible regions. -/
  | unknown {visible a b u us vs} (covers : Covers visible u) (rest : Walk bound visible a b us vs) :
      Walk bound visible a b (u :: us) (u :: vs)
  | left {visible a b u us vs} (row : Private visible a u) (enough : row.row.summary.threshold ≤ bound)
      (rest : Walk bound visible row.next b us vs) : Walk bound visible a b (u :: us) vs
  | right {visible a b u us vs} (row : Private visible b u) (enough : row.row.summary.threshold ≤ bound)
      (rest : Walk bound visible a row.next us vs) : Walk bound visible a b us (u :: vs)
  /-- Hidden regions become visible, for instance because the next statement
  captures them. Both sides must hold the same content there. -/
  | reveal {visible a b us vs} (more : Nat → Prop) (grows : ∀ r, visible r → more r) (some_hidden : ∃ r, ¬ more r)
      (same : ∀ r, more r → ¬ visible r → SameRow r a b)
      (closed : ∀ x y, more x.addr.region → ¬ visible x.addr.region → Edge a x y → more y.addr.region)
      (rest : Walk bound more a b us vs) : Walk bound visible a b us vs

private theorem Meeting.reveal {a b : State World.probe} {s t : State w} (h : Meeting visible a b s t)
    {more : Nat → Prop} (grows : ∀ r, visible r → more r) (some_hidden : ∃ r, ¬ more r)
    (same : ∀ r, more r → ¬ visible r → SameRow r a b)
    (closed : ∀ x y, more x.addr.region → ¬ visible x.addr.region → Edge a x y → more y.addr.region) :
    Meeting more a b s t := by
  refine ⟨⟨fun r seen => ?_, h.near.sizes, h.near.rest⟩, some_hidden, h.root,
    ⟨fun x mem => grows _ (h.access.handed x mem), by simp, fun x y seen edge => ?_⟩,
    ⟨fun job mem node at_ => grows _ (h.roots.queued job mem node at_),
      fun v mem node at_ => grows _ (h.roots.errors v mem node at_)⟩,
    fun r out => h.left r fun seen => out (grows r seen), fun r out => h.right r fun seen => out (grows r seen)⟩
  · by_cases old : visible r
    · exact h.near.rows r old
    · have l := h.left r old
      have m := same r seen old
      have r := h.right r old
      exact ⟨l.1.trans (m.1.trans r.1.symm), l.2.trans (m.2.trans r.2.symm)⟩
  · by_cases old : visible x.addr.region
    · exact grows _ (h.access.closed x y old edge)
    · exact closed x y seen old ((h.left _ old).edge edge)

/-- Two orders that can be walked side by side have the same visible result:
equal final states, or the same throw or stop with nothing visible changed. -/
theorem Walk.runs {bound : Nat} {a b : State World.probe} {us vs : List LinkedUnit}
    (walk : Walk bound visible a b us vs) {s t : State w} (h : Meeting visible a b s t) {n : Nat}
    (enough : bound ≤ n+2) : SameAt (Machine.runUnits (n+2) us s) (Machine.runUnits (n+2) vs t) := by
  induction walk generalizing s t with
  | @done visible a b same =>
    have eq : s = t := by
      have row (r : Nat) : SameRow r s t := by
        by_cases seen : visible r
        · exact h.near.rows r seen
        · have m := same r seen
          exact ⟨(h.left r seen).1.trans (m.1.trans (h.right r seen).1.symm),
            (h.left r seen).2.trans (m.2.trans (h.right r seen).2.symm)⟩
      have heap : t.heap = s.heap := Array.ext_getElem? fun r => (row r).1.symm
      have cells : t.cells = s.cells := Array.ext_getElem? fun r => (row r).2.symm
      rw [h.near.rest, heap, cells]
    rw [eq]
    exact .refl _
  | unknown covers _ ih => exact h.unknown covers n _ _ fun _ _ next => ih next
  | left row within _ ih =>
    rw [row.run h.left h.root (Nat.le_trans within enough)]
    exact ih (h.left_known row)
  | right row within _ ih =>
    have root : t.region = 0 := by rw [h.near.rest]; exact h.root
    rw [row.run h.right root (Nat.le_trans within enough)]
    exact ih (h.right_known row)
  | reveal more grows some_hidden same closed _ ih => exact ih (h.reveal grows some_hidden same closed)

/-- The walk from a linked state. The realm starts out visible, together with
everything it refers to. -/
theorem Walk.linked {bound : Nat} {ready : State World.probe} {us vs : List LinkedUnit}
    (walk : Walk bound visible ready ready us vs) (root : ready.region = 0) (some_hidden : ∃ r, ¬ visible r)
    (access : Access [] (Reached visible) ready) (w : World) (d : Display) {n : Nat} (enough : bound ≤ n+2) :
    SameAt (Machine.runUnits (n+2) us (linkState w d ready)) (Machine.runUnits (n+2) vs (linkState w d ready)) := by
  refine walk.runs (s := linkState w d ready) (t := linkState w d ready)
    ⟨⟨fun _ _ => ⟨rfl, rfl⟩, ⟨rfl, rfl⟩, rfl⟩, some_hidden, root, ⟨access.handed, by simp, fun x y seen edge => ?_⟩,
      (by constructor <;> simp [linkState]), fun _ _ => ⟨rfl, rfl⟩, fun _ _ => ⟨rfl, rfl⟩⟩ enough
  exact access.closed x y seen ((show SameRow x.addr.region (linkState w d ready) ready from ⟨rfl, rfl⟩).edge edge)

end Debundle.Checker.TwoRuns
end
