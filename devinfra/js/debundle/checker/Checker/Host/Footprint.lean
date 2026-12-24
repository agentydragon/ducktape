module

public import Checker.Host.Allocation
public import Checker.Machine.Footprint.Summary
import Checker.Host.Preservation
import Checker.Machine.LexicalRead
import EsmSplit.CoreJS.Footprint.Reachability

public section

/-! Moving a summarized statement ahead of statements the checker cannot follow.

A `Summary` lists what the row needs and the edits it makes. An envelope of
regions holds everything the peers can reach: the realm, the host's handles,
their own regions and captures, and whatever those lead to. The row may move
when it edits only regions outside the envelope, and each point it needs is
either outside too or a binding that the peers only read. Neither side is
selected by its syntax. -/

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily Footprint

variable {w : World} {α : Type}

/-- The region whose row holds the point. The host's answers have none. -/
@[expose] def pointRegion? : Point → Option Nat
  | .binding a | .slot a | .object a => some a.region
  | .bindingCount r | .objectCount r => some r
  | .answer .. => none

@[expose] def editRegion : Edit → Nat
  | .assign a _ | .bind a _ | .alloc a _ | .replace a _ => a.region

/-! ## Edits outside the envelope -/

/-- An edit replaces one region, by a function of what that region held. -/
private theorem edit_put (e : Edit) {s t : State w} (heap : t.heap[editRegion e]? = s.heap[editRegion e]?)
    (cells : t.cells[editRegion e]? = s.cells[editRegion e]?) :
    ∃ H C, e.run s = s.put (editRegion e) H C ∧ e.run t = t.put (editRegion e) H C := by
  cases e with
  | assign a v =>
    refine ⟨s.heap[a.region]?.getD #[], (s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }, ?_, ?_⟩
    · simp only [Edit.run, State.assign, State.put, editRegion, modify_eq_set! _ _ _ #[], set!_same rfl]
    · simp only [editRegion] at heap cells
      simp only [Edit.run, State.assign, State.put, editRegion, modify_eq_set! _ _ _ #[], ← heap, ← cells, set!_same rfl]
  | bind a b =>
    refine ⟨s.heap[a.region]?.getD #[], (s.cells[a.region]?.getD #[]).push b, ?_, ?_⟩
    · simp only [Edit.run, State.put, editRegion, modify_eq_set! _ _ _ #[], set!_same rfl]
    · simp only [editRegion] at heap cells
      simp only [Edit.run, State.put, editRegion, modify_eq_set! _ _ _ #[], ← heap, ← cells, set!_same rfl]
  | alloc a o =>
    refine ⟨(s.heap[a.region]?.getD #[]).push o, s.cells[a.region]?.getD #[], ?_, ?_⟩
    · simp only [Edit.run, State.put, editRegion, modify_eq_set! _ _ _ #[], set!_same rfl]
    · simp only [editRegion] at heap cells
      simp only [Edit.run, State.put, editRegion, modify_eq_set! _ _ _ #[], ← heap, ← cells, set!_same rfl]
  | replace a o =>
    refine ⟨(s.heap[a.region]?.getD #[]).modify a.index fun _ => o, s.cells[a.region]?.getD #[], ?_, ?_⟩
    · simp only [Edit.run, State.put, editRegion, modify_eq_set! _ _ _ #[], set!_same rfl]
    · simp only [editRegion] at heap cells
      simp only [Edit.run, State.put, editRegion, modify_eq_set! _ _ _ #[], ← heap, ← cells, set!_same rfl]

/-- The edits, applied to whichever state a computation ended in. -/
private def through (es : List Edit) : Res w α → Res w α
  | .ok a t => .ok a (runAll es t)
  | .throw v t => .throw v (runAll es t)
  | .unknown why t => .unknown why (runAll es t)
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- A row that completes leaves region zero current. -/
private def leave : Res w α → Res w α
  | .ok a t => .ok a { t with region := 0 }
  | r => r

private theorem inRegion_leave (id : Nat) (m : M w α) (s : State w) :
    CoreJS.inRegion id m s = leave (m { s with region := id+1 }) := by
  rw [inRegion_result]
  cases m { s with region := id+1 } <;> rfl

private theorem leave_through (es : List Edit) (r : Res w α) : leave (through es r) = through es (leave r) := by
  cases r <;> simp only [leave, through, runAll_setRegion]

variable {G : Nat → Prop} {R : Addr → Prop} {A : HeapNode → Prop} {P : α → Prop} {hidden : Nat → Prop}

private theorem runAll_access {es : List Edit} {s : State w} (away : ∀ r, hidden r → Away r R A)
    (outside : ∀ e ∈ es, hidden (editRegion e)) (access : Access [] A s) : Access [] A (runAll es s) := by
  induction es generalizing s with
  | nil => exact access
  | cons e es ih =>
    obtain ⟨H, C, eq, _⟩ := edit_put e (s := s) rfl rfl
    refine ih (fun e mem => outside e (.tail _ mem)) ?_
    change Access [] A (e.run s)
    rw [eq]
    exact access.put (away _ (outside e (.head _))) H C

/-- Edits of regions that a computation frames commute with it, however it ends. -/
private theorem runAll_through {m : M w α} {es : List Edit} {s : State w} (away : ∀ r, hidden r → Away r R A)
    (frame : ∀ r, hidden r → ReachFrame G r R [] A P m) (outside : ∀ e ∈ es, hidden (editRegion e))
    (runs : ∀ r, hidden r → Runs G r s.region) (access : Access [] A s) :
    m (runAll es s) = through es (m s) := by
  induction es generalizing s with
  | nil => cases h : m s <;> exact h
  | cons e es ih =>
    have here := outside e (.head _)
    have framed := (frame _ here).framesAt s access (runs _ here)
    have rest := fun e mem => outside e (.tail _ mem)
    have one : m (e.run s) = through [e] (m s) := by
      obtain ⟨H, C, eq, _⟩ := edit_put e (s := s) rfl rfl
      have kept := framed.preserves
      rw [eq, framed.replace]
      cases h : m s with
      | ok _ t | throw _ t | unknown _ t =>
        rw [h] at kept
        obtain ⟨H', C', eq', eq''⟩ := edit_put e kept.heap kept.cells
        have same := State.put_congr_view kept.heap.symm kept.cells.symm (eq.symm.trans eq')
        simp only [Res.put, through, runAll, List.foldl_cons, List.foldl_nil, eq'', same]
      | fuel | violated => rfl
    have access' : Access [] A (e.run s) :=
      runAll_access (es := [e]) away (fun _ mem => List.mem_singleton.mp mem ▸ here) access
    refine (ih rest (fun r h => by rw [Edit.run_region]; exact runs r h) access').trans ?_
    rw [one]
    cases m s <;> rfl

private theorem runAll_rest (es : List Edit) (s : State w) :
    (runAll es s).out = s.out ∧ (runAll es s).jobs = s.jobs ∧ (runAll es s).microtaskErrors = s.microtaskErrors := by
  induction es generalizing s with
  | nil => exact ⟨rfl, rfl, rfl⟩
  | cons e es ih =>
    obtain ⟨out, jobs, errors⟩ := ih (e.run s)
    exact ⟨out.trans (by cases e <;> rfl), jobs.trans (by cases e <;> rfl), errors.trans (by cases e <;> rfl)⟩

private theorem runAll_node {es : List Edit} {s : State w} {a : Addr} (outside : ∀ e ∈ es, editRegion e ≠ a.region) :
    (runAll es s).objAt a = s.objAt a ∧ (runAll es s).cellAt a = s.cellAt a := by
  induction es generalizing s with
  | nil => exact ⟨rfl, rfl⟩
  | cons e es ih =>
    obtain ⟨H, C, eq, _⟩ := edit_put e (s := s) rfl rfl
    obtain ⟨objs, cells⟩ := ih (s := e.run s) fun e mem => outside e (.tail _ mem)
    have ne := Ne.symm (outside e (.head _))
    refine ⟨objs.trans ?_, cells.trans ?_⟩
    · rw [eq, State.objAt_put, ite_eq_right ne]
    · rw [eq, State.cellAt_put, ite_eq_right ne]

/-- An observer that holds only the envelope cannot see the edits. -/
private theorem runAll_visible {es : List Edit} {s : State w} (away : ∀ r, hidden r → Away r R A)
    (realm : ∀ node : HeapNode, node.addr.region = 0 → A node) (outside : ∀ e ∈ es, hidden (editRegion e))
    (access : Access [] A s) (roots : CheckpointRoots A s) : VisibleFrame A s (runAll es s) := by
  obtain ⟨out, jobs, errors⟩ := runAll_rest es s
  have node {n : HeapNode} (h : A n) : ∀ e ∈ es, editRegion e ≠ n.addr.region :=
    fun e mem eq => (away _ (outside e mem)).region n h eq.symm
  exact ⟨(runAll_world es s).symm, out.symm, jobs.symm, errors.symm, realm, access.handed, roots.queued, roots.errors,
    access.closed, fun _ h => (runAll_node (node h)).1.symm, fun _ h => (runAll_node (node h)).2.symm⟩

/-! ## The law -/

/-- What the envelope `A` must satisfy for a row that edits `es` and needs
`needs`. The peers read the bindings `R` directly and cannot reach them in any
other way, so those keep the values of `base`. -/
private structure Separate (G : Nat → Prop) (hidden : Nat → Prop) (R : Addr → Prop) (A : HeapNode → Prop)
    (es : List Edit) (needs : List Point) : Prop where
  away : ∀ r, hidden r → Away r R A
  realm : ∀ node : HeapNode, node.addr.region = 0 → A node
  fixed : ∀ r, hidden r → ∀ c, R c → c.region ≠ r
  edits : ∀ e ∈ es, hidden (editRegion e)
  needs : ∀ p ∈ needs, (∃ r, pointRegion? p = some r ∧ hidden r) ∨ ∃ c, p = .binding c ∧ R c

/-- A frame keeps the view of every point in its region and every binding it protects. -/
private theorem views {s : State World.probe} {z t : State w} {needs : List Point} {es : List Edit}
    (sep : Separate G hidden R A es needs) (kept : ∀ r, hidden r → Preserves r R z t)
    (some_ : ∃ r, hidden r) (alike : Alike needs s z) : Alike needs s t := by
  intro p mem
  refine .trans ?_ (alike p mem)
  rcases sep.needs p mem with ⟨r, at_r, h⟩ | ⟨c, rfl, h⟩
  · have row := kept r h
    cases p with
    | binding a | slot a | object a =>
      cases at_r
      simp only [Point.view, State.cellAt, State.objAt, row.heap, row.cells]
    | bindingCount | objectCount =>
      cases at_r
      simp only [Point.view, row.heap, row.cells]
    | answer => cases at_r
  · obtain ⟨r, hr⟩ := some_
    exact congrArg View.binding ((kept r hr).reads c h)

open MachineLexicalRead in
/-- Peers that may call the host, call back into the program, throw or stop
run the same before and after the row. They never see its edits, on any exit,
and if they all return the row finds what it needs unchanged. -/
private theorem exchanged {s : State World.probe} {row : LinkedUnit} {n : Nat} {es : List Edit} {needs : List Point}
    {base : Addr → Option Binding} (sep : Separate G hidden R A es needs) (own : hidden (row.id+1))
    (run : ∀ z : State w, Alike needs s z → step (n+2) row z = .ok .normal { runAll es z with region := 0 })
    (peers : List LinkedUnit) (ok : ∀ u ∈ peers, (∀ r, hidden r → Runs G r (u.id+1)) ∧
      ∀ r, hidden r → FrameOn G r R base A (FlowSafe A) (Machine.execStmt (n+2) u.env u.stmt : M w Flow))
    {z : State w} (access : Access [] A z) (roots : CheckpointRoots A z) (root : z.region = 0)
    (fixed : Fixed R base z) (alike : Alike needs s z) :
    SameAt (Machine.runUnits (n+2) (peers ++ [row]) z) (Machine.runUnits (n+2) peers (runAll es z)) := by
  induction peers generalizing z with
  | nil =>
    have at_root : ({ runAll es z with region := 0 } : State w) = runAll es z := by
      rw [← runAll_setRegion]
      cases z; cases root; rfl
    simp only [List.nil_append, cons, M.bind_apply, run z alike, at_root]
    exact .refl _
  | cons u peers ih =>
    obtain ⟨runs, frame⟩ := ok u (by simp)
    let act : M w Flow := during R base (Machine.execStmt (n+2) u.env u.stmt)
    let z' : State w := { z with region := u.id+1 }
    have fixed' : Fixed R base z' := fixed
    have access' : Access [] A z' := access.withRegion _
    have moved : act (runAll es z') = through es (act z') := runAll_through sep.away frame sep.edits runs access'
    have still : Fixed R base (runAll es z') := fun c hc =>
      (runAll_node fun e mem eq => sep.fixed _ (sep.edits e mem) c hc eq.symm).2.trans (fixed' c hc)
    have early : step (n+2) u z = leave (act z') := by
      rw [step, inRegion_leave]
      exact congrArg leave (during_of fixed').symm
    have late : step (n+2) u (runAll es z) = through es (leave (act z')) := by
      rw [step, inRegion_leave, ← leave_through, ← moved, ← runAll_setRegion]
      exact congrArg leave (during_of still).symm
    have graph := (frame _ own).accessible z' access' (runs _ own)
    have kept := (frame _ own).checkpoint z' access' (runs _ own) ⟨roots.queued, roots.errors⟩
    have rows := fun r h => (frame r h).preserves z' access' (runs r h)
    change (act z').Accessible _ _ _ at graph
    change (act z').StateOutcome _ at kept
    change ∀ r, hidden r → (act z').Preserves r R z' at rows
    rw [List.cons_append, cons, cons, M.bind_apply, M.bind_apply, early, late]
    cases ran : act z' with
    | ok f t =>
      rw [ran] at graph kept rows
      have kept : CheckpointRoots A t := kept
      refine ih (fun v mem => ok v (by simp [mem])) (graph.2.withRegion 0) ⟨kept.queued, kept.errors⟩ rfl
        (fun c hc => ((rows _ own).reads c hc).trans (fixed c hc)) ?_
      have seen := views sep rows ⟨_, own⟩ (fun p mem => by cases p <;> exact alike _ mem)
      exact fun p mem => by cases p <;> exact seen _ mem
    | throw v t =>
      rw [ran] at graph kept
      exact .ofThrow ⟨A, runAll_visible sep.away sep.realm sep.edits graph.2 kept, graph.1⟩
    | unknown why t =>
      rw [ran] at graph kept
      have same := (runAll_visible sep.away sep.realm sep.edits graph kept).snapshot_eq
        (show SafeVal A .undef by simp [SafeVal, Val.nodes])
      exact ⟨fun _ => by simp [leave, through], fun _ _ => by simp only [leave, through, Observes, same]⟩
    | fuel | violated => exact .refl _

/-! ## Checking a row -/

/-- Bindings in the envelope that the row needs. The peers may read them, so
they are left out of the nodes that the peers may use in any other way. -/
private def sharedReads (visible : Std.HashSet Nat) (needs : List Point) : List Addr :=
  (needs.filterMap fun
    | .binding a => if a.region ∈ visible then some a else none
    | _ => none).eraseDups

private def usable (visible : Std.HashSet Nat) (sources : List Addr) (node : HeapNode) : Bool :=
  decide (node.addr.region ∈ visible) && !sources.any (fun c => node == .cell c)

/-- The peers keep `sources` fixed and otherwise stay within the envelope. -/
private structure Confined (s : State World.probe) (peers : List LinkedUnit) (visible : Std.HashSet Nat)
    (sources : List Addr) : Prop where
  access : accessOk s [] (usable visible sources)
  peers : ∀ u ∈ peers, u.id+1 ∈ visible ∧ (∀ c ∈ sources, c.region ≠ u.id+1) ∧
    MachineLexicalRead.ReadsStmt (· ∈ sources) s.cellAt (usable visible sources · = true) u.env u.stmt

private theorem usable_nil (visible : Std.HashSet Nat) :
    usable visible [] = visibleToCall (fun r => r ∉ visible) := by
  funext node
  simp [usable, visibleToCall]

private def confined? {s : State World.probe} {peers : List LinkedUnit} (f : AllocationFrame s peers)
    (sources : List Addr) : Option (PLift (Confined s peers f.visible sources)) :=
  if empty : sources = [] then
    some ⟨by
      subst empty
      refine ⟨usable_nil _ ▸ f.closed.2.1, fun u mem => ?_⟩
      obtain ⟨inside, nodes, supported⟩ := f.closed.2.2 u mem
      refine ⟨by simpa using inside, by simp, .closed supported ?_⟩
      rw [usable_nil]
      exact List.all_eq_true.mp nodes⟩
  else if ok : accessOk s [] (usable f.visible sources) ∧ ∀ u ∈ peers, (∀ c ∈ sources, c.region ≠ u.id+1) ∧
      (MachineLexicalRead.checkStmt sources s.cellAt (usable f.visible sources) u.env u.stmt).isSome then
    some ⟨ok.1, fun u mem => ⟨by simpa using (f.closed.2.2 u mem).1, (ok.2 u mem).1,
      (Option.get _ (ok.2 u mem).2).down⟩⟩
  else none

/-- The row edits only hidden regions and needs nothing the peers can change. -/
private def Apart (visible : Std.HashSet Nat) (row : LinkedUnit) (es : List Edit) (needs : List Point) : Prop :=
  0 ∈ visible ∧ row.id+1 ∉ visible ∧ (∀ e ∈ es, editRegion e ∉ visible) ∧
    ∀ p ∈ needs, match p with
      | .binding _ => True
      | p => (pointRegion? p).any (fun r => decide (r ∉ visible)) = true

private instance {visible row es needs} : Decidable (Apart visible row es needs) := by
  unfold Apart
  have (p : Point) : Decidable (match p with
      | .binding _ => True
      | p => (pointRegion? p).any (fun r => decide (r ∉ visible)) = true) := by
    split <;> infer_instance
  infer_instance

open MachineLexicalRead in
private theorem separated {visible : Std.HashSet Nat}
    {row : LinkedUnit} {es : List Edit} {needs : List Point} (apart : Apart visible row es needs)
    (rooted : ∀ c ∈ sharedReads visible needs, c.region ≠ 0) :
    Separate (fun g => g ∈ visible ∧ ∀ c ∈ sharedReads visible needs, c.region ≠ g) (· ∉ visible)
      (· ∈ sharedReads visible needs) (usable visible (sharedReads visible needs) · = true) es needs := by
  have inside {node} (h : usable visible (sharedReads visible needs) node = true) :
      node.addr.region ∈ visible ∧ ∀ c ∈ sharedReads visible needs, node ≠ .cell c := by
    simpa [usable] using h
  have shared {c} (h : c ∈ sharedReads visible needs) : c.region ∈ visible := by
    obtain ⟨p, _, hp⟩ := List.mem_filterMap.mp (List.mem_eraseDups.mp h)
    cases p <;> simp at hp
    exact hp.2 ▸ hp.1
  refine ⟨fun r h => ⟨fun node ok eq => h (eq ▸ (inside ok).1), fun a ok mem => (inside ok).2 a mem rfl⟩, ?_,
    fun r h c mem eq => h (eq ▸ shared mem), apart.2.2.1, fun p mem => ?_⟩
  · intro node zero
    simp only [usable, zero, apart.1, decide_true, Bool.true_and, Bool.not_eq_true', List.any_eq_false, beq_iff_eq]
    exact fun c mem eq => rooted c mem (by simpa [eq, HeapNode.addr] using zero)
  · have need := apart.2.2.2 p mem
    cases p with
    | binding a =>
      by_cases h : a.region ∈ visible
      · exact .inr ⟨a, rfl, List.mem_eraseDups.mpr (List.mem_filterMap.mpr ⟨_, mem, by simp [h]⟩)⟩
      · exact .inl ⟨_, rfl, h⟩
    | answer => simp [pointRegion?] at need
    | _ => exact .inl ⟨_, rfl, by simpa [pointRegion?] using need⟩

private theorem link_edits (w : World) (d : Display) (es : List Edit) (s : State World.probe) :
    runAll es (linkState w d s) = linkState w d (runAll es s) := by
  induction es generalizing s with
  | nil => rfl
  | cons e es ih =>
    change runAll es (e.run (linkState w d s)) = linkState w d (runAll es (e.run s))
    rw [← ih]
    cases e <;> rfl

private theorem closedAfter {s : State World.probe} {peers : List LinkedUnit} (f : AllocationFrame s peers)
    {es : List Edit} (outside : ∀ e ∈ es, editRegion e ∉ f.visible) :
    ClosedWindow (fun r => r ∉ f.visible) { runAll es s with region := 0 } peers := by
  refine ⟨rfl, accessOk_iff.mpr (Access.withRegion ?_ 0), f.closed.2.2⟩
  refine runAll_access (R := fun _ => False) (hidden := (· ∉ f.visible)) (fun r h => ⟨?_, fun _ _ h => h⟩) outside
    (accessOk_sound f.closed.2.1)
  intro node ok eq
  exact (of_decide_eq_true ok) (eq.symm ▸ h)

/-- A summary of a row that runs to its end. No promised answer is offered: an
answer has no region, and a peer may replace the built-in it comes from. -/
structure Completes (s : State World.probe) (row : LinkedUnit) where
  summary : Summary s row
  normal : summary.exit matches .ok .normal

def completes? (s : State World.probe) (row : LinkedUnit) : Option (Completes s row) := do
  let x ← summary? (fun _ => none) s row
  if normal : x.exit matches .ok .normal then return ⟨x, normal⟩ else none

open MachineLexicalRead in
/-- Move a summarized row ahead of every peer. The envelope holds in the
reached state, so any alias, closure or registered callback that leads to the
row's regions refuses it. -/
def Completes.ahead? {s : State World.probe} {peers : List LinkedUnit} {row : LinkedUnit} (c : Completes s row)
    (ps : List HostPromise) (f : AllocationFrame s peers) :
    Option ((h : Advances ps s peers row) × AllocationFrame h.next peers) := do
  let ⟨x, normal⟩ := c
  let .isTrue apart := (inferInstance : Decidable (Apart f.visible row x.edits x.needs)) | none
  let sources := sharedReads f.visible x.needs
  let .isTrue rooted := (inferInstance : Decidable (∀ c ∈ sources, c.region ≠ 0)) | none
  let ⟨peersOk⟩ ← confined? f sources
  have noAnswer {w : World} (t : State w) : Answered x.needs t := fun ref value mem => by
    simpa [pointRegion?] using apart.2.2.2 _ mem
  have run (w : World) (n : Nat) (enough : x.threshold ≤ n+2) (z : State w) (alike : Alike x.needs s z) :
      step (n+2) row z = .ok .normal { runAll x.edits z with region := 0 } := by
    have ran := (x.runs w Val.host z alike.agree).2 (noAnswer z) (n+2)
    rw [ite_eq_right (Nat.not_lt.mpr enough), fillAll_same] at ran
    refine ran.trans ?_
    cases exit : x.exit with
    | ok f => cases f <;> simp_all [ending]
    | error => simp [exit] at normal
  have start (w : World) (d : Display) : Alike x.needs s (linkState w d s) := fun p _ => by cases p <;> rfl
  return ⟨⟨x.threshold, { runAll x.edits s with region := 0 }, fun w d n enough => by
      rw [run w n enough _ (start w d), link_edits]; rfl, by
    intro w _ d n enough
    have sep := separated apart rooted
    refine (exchanged (base := s.cellAt) sep apart.2.1 (run w n enough) peers (fun u mem => ?_)
      (accessOk_sound (s := linkState w d s) peersOk.access) (by constructor <;> simp [linkState]) f.closed.1
      (fun _ _ => rfl) (start w d)).trans ?_
    · obtain ⟨inside, other, reads⟩ := peersOk.peers u mem
      have row_ (a : Addr) (g : a.region ∈ f.visible ∧ ∀ c ∈ sources, c.region ≠ a.region) :
          usable f.visible sources (.obj a) = true ∧ usable f.visible sources (.cell a) = true := by
        simp only [usable, HeapNode.addr, g.1, decide_true, Bool.true_and, Bool.not_eq_true', List.any_eq_false,
          beq_iff_eq, reduceCtorEq, not_false_eq_true, implies_true, HeapNode.cell.injEq, true_and]
        exact fun c hc eq => g.2 c hc (by rw [eq])
      refine ⟨fun r h => ⟨fun eq => h (eq ▸ inside), inside, other⟩, fun r h =>
        statement (sep.away r h) (sep.fixed r h) (fun a g => (row_ a g.2).1) (fun a g => (row_ a g.2).2)
          (fun i => sep.realm _ rfl) reads n⟩
    · rw [cons _ row, M.bind_apply, run w n enough _ (start w d)]
      have at_root : ({ runAll x.edits (linkState w d s) with region := 0 } : State w) =
          runAll x.edits (linkState w d s) := by
        rw [← runAll_setRegion]
        congr 1
        exact congrArg (fun r => { linkState w d s with region := r }) f.closed.1.symm
      rw [at_root]
      exact .refl _⟩, f.visible, closedAfter f apart.2.2.1⟩

/-- The same rule where no earlier step left an envelope to extend. -/
def summarized? (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit) (row : LinkedUnit)
    (roots : Thunk (Option (PeerRoots peers)) := Thunk.mk fun _ => PeerRoots.ofList? peers) : Option (Advances ps s peers row) := do
  let c ← completes? s row
  return (← c.ahead? ps (← ((← roots.get).propose s).frame?)).1

end Debundle.Checker.HostRotation
end
