module

public import Checker.IsolatedInitializer
public import Checker.Machine.Region
public import Checker.Machine.Scope.Check
public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
public import EsmSplit.CoreJS.Private.PrivateReplay
public import EsmSplit.CoreJS.StatementFrame
import EsmSplit.CoreJS.Machine.MachineCallIsolation

@[expose] public section

namespace Debundle.Checker.MachinePrivateReset

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

/-- The free bindings and allocation region must both be outside the private
row. Scope agreement lets the machine run in its actual linked environment. -/
def safe (r : Nat) (u : LinkedUnit) : Bool :=
  u.id + 1 != r && (u.env.capture u.stmt.free).nodes.all (outsideRegion r) &&
    MachineScope.supported u.stmt

/-- A statement whose captures avoid the private region frames its whole
store, including on abrupt exits and during reentrant machine calls. -/
theorem statementFrame {w : World} {r : Nat} {u : LinkedUnit}
    (nz : r ≠ 0) (ok : safe r u) (n : Nat) :
    ReachFrame (fun _ => True) r (fun _ => False) [] (Outside r) (FlowSafe (Outside r))
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
  simp only [safe, Bool.and_eq_true, bne_iff_ne, List.all_eq_true] at ok
  let e := u.env.capture u.stmt.free
  have scope := MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) ok.2 n
  have env : Env.Safe (Outside r) e := fun node mem =>
    (outsideRegion_iff _ _).mp (ok.1.2 node mem)
  have frame := ((outsideRowFrames w nz (n+2)).execute [] (by simp)
    (.stmt e u.stmt, []) ⟨env, savedRoots_nil⟩).bind fun _ h => h.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
  unfold e at frame
  rw [scope] at frame
  exact frame

/-- A call whose only roots are global or in its own region does not
see private allocations. These can include closures capturing other
private bindings. Check closure only on the accessible part of the heap. -/
def reachable (u : LinkedUnit) (node : HeapNode) : Bool :=
  node.addr.region == 0 || node.addr.region == u.id+1

def Within (u : LinkedUnit) (node : HeapNode) : Prop := reachable u node = true

def Region (u : LinkedUnit) (g : Nat) : Prop := g = 0 ∨ g = u.id + 1

theorem withinRealm (u : LinkedUnit) (node : HeapNode) (zero : node.addr.region = 0) : Within u node := by
  simp [Within, reachable, zero]

theorem withinAway {u : LinkedUnit} {r : Nat} (nz : r ≠ 0) (other : u.id+1 ≠ r) :
    Away r (fun _ => False) (Within u) := by
  refine ⟨?_,fun _ _ h => h⟩
  intro node allowed
  simp only [Within, reachable, Bool.or_eq_true, beq_iff_eq] at allowed
  rcases allowed with h | h <;> omega

theorem privateFrameWith {R : Addr → Prop} {w : World} {r : Nat} {u : LinkedUnit}
    (away : Away r R (Within u))
    (roots : (u.env.capture u.stmt.free).nodes.all (reachable u))
    (supported : MachineScope.supported u.stmt) (n : Nat) :
    ReachFrame (Region u) r R [] (Within u) (FlowSafe (Within u))
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow) := by
  have frames := machineFrames (W := w) (G := Region u) (n+2) away
    (by intro a h; simpa [Region,Within,reachable,HeapNode.addr] using h.2)
    (by intro a h; simpa [Region,Within,reachable,HeapNode.addr] using h.2)
    (by intro i; simp [Within,reachable,HeapNode.addr])
  let e := u.env.capture u.stmt.free
  have env : Env.Safe (Within u) e := List.all_eq_true.mp roots
  have frame := (frames.execute [] (by simp) (.stmt e u.stmt, []) ⟨env,savedRoots_nil⟩).bind
    fun _ ok => ok.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
  unfold e at frame
  rw [MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) supported n] at frame
  exact frame

theorem keptPrivateFromAccess {w : World} {s t : State w} {r : Nat} {u : LinkedUnit} {f : Flow}
    (nz : r ≠ 0) (other : u.id+1 ≠ r)
    (closed : Access [] (Within u) s)
    (roots : (u.env.capture u.stmt.free).nodes.all (reachable u))
    (supported : MachineScope.supported u.stmt) (n : Nat)
    (ran : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t) :
    IsolatedInitializer.Kept r s t := by
  have frame := privateFrameWith (w := w) (withinAway nz other) roots supported n
  have kept := frame.preserves _ (closed.withRegion (u.id+1)) ⟨other,Or.inr rfl⟩
  obtain ⟨mid, done, rfl⟩ := inRegion_ok_state ran
  rw [done] at kept
  change Preserves r _ _ mid at kept
  constructor
  · intro a region
    change mid.cellAt a = s.cellAt a
    simp only [State.cellAt, region, kept.cells]
  · intro a region
    change mid.objAt a = s.objAt a
    simp only [State.objAt, region, kept.heap]

theorem keptPrivate {w : World} {s t : State w} {r : Nat} {u : LinkedUnit} {f : Flow}
    (nz : r ≠ 0) (other : u.id+1 ≠ r)
    (closed : accessOk s [] (reachable u))
    (roots : (u.env.capture u.stmt.free).nodes.all (reachable u))
    (supported : MachineScope.supported u.stmt) (n : Nat)
    (ran : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t) :
    IsolatedInitializer.Kept r s t :=
  keptPrivateFromAccess nz other (accessOk_sound closed) roots supported n ran

/-- A permitted statement retains the promised absence of this key,
even if it mutates other properties on the prototype. -/
theorem keptAbsent {w : World} {s t : State w} {r : Nat} {u : LinkedUnit} {f : Flow}
    (nz : r ≠ 0) (closed : Access [] (Outside r) s) (ok : safe r u) (n : Nat)
    (ran : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t)
    {key : PropertyKey} {promise : String} (offered : (key,promise) ∈ w.absentRootKeys)
    (absent : s.RootOwnAbsent key) : t.RootOwnAbsent key := by
  have frame := statementFrame (w := w) nz ok n
  simp only [safe, Bool.and_eq_true, bne_iff_ne] at ok
  have preserved := frame.preserves _ (closed.withRegion (u.id+1)) ⟨ok.1.1,trivial⟩
  obtain ⟨mid, done, rfl⟩ := inRegion_ok_state ran
  rw [done] at preserved
  change Preserves r _ _ mid at preserved
  exact preserved.rootOwnAbsent (Nat.succ_ne_zero _) key promise offered absent

/-- A completed statement retains the entire protected row. This also
protects a dependent read through the object stored in a binding. -/
theorem keptRow {w : World} {s t : State w} {r : Nat} {u : LinkedUnit} {f : Flow}
    (nz : r ≠ 0) (closed : Access [] (Outside r) s) (ok : safe r u) (n : Nat)
    (ran : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t) :
    IsolatedInitializer.Kept r s t := by
  have frame := statementFrame (w := w) nz ok n
  simp only [safe, Bool.and_eq_true, bne_iff_ne] at ok
  have preserved := frame.preserves _ (closed.withRegion (u.id+1)) ⟨ok.1.1,trivial⟩
  obtain ⟨mid, done, rfl⟩ := inRegion_ok_state ran
  rw [done] at preserved
  change Preserves r _ _ mid at preserved
  constructor
  · intro a region
    change mid.cellAt a = s.cellAt a
    simp only [State.cellAt, region, preserved.cells]
  · intro a region
    change mid.objAt a = s.objAt a
    simp only [State.objAt, region, preserved.heap]

/-- Moving a private write before the statement replays exactly that write
in the reply. All other cells, allocations and host effects are retained. -/
theorem replayWrite {w : World} {s : State w} {u : LinkedUnit} {a : Addr}
    (nz : a.region ≠ 0) (closed : Access [] (Outside a.region) s) (ok : safe a.region u)
    (n : Nat) (v : Val) :
    let run := inRegion u.id (Machine.execStmt (n+2) u.env u.stmt : M w Flow)
    run (s.assign a v) = PrivateFrame.replay a v (run s) := by
  have frame := statementFrame (w := w) nz ok n
  simp only [safe, Bool.and_eq_true, bne_iff_ne] at ok
  have atRow := frame.framesAt _ (closed.withRegion (u.id+1)) ⟨ok.1.1,trivial⟩
  dsimp only
  rw [inRegion_result, inRegion_result]
  have eq := (atRow.replayAssign a v).1
  change Machine.execStmt (n+2) u.env u.stmt {s.assign a v with region := u.id+1} = _ at eq
  rw [eq]
  cases Machine.execStmt (n+2) u.env u.stmt {s with region := u.id+1} <;> rfl

/-- Replacing a region outside the request and checkpoint roots preserves
the visible graph, including every queued reaction and microtask error. -/
theorem visibleAway {A : HeapNode → Prop} {w : World} {s : State w} {r : Nat}
    (away : Away r (fun _ => False) A) (realm : ∀ node : HeapNode, node.addr.region = 0 → A node)
    (closed : Access [] A s) (roots : CheckpointRoots A s)
    (heap : Array Obj) (cells : Array Binding) :
    VisibleFrame A s (s.put r heap cells) := by
  refine ⟨rfl, rfl, rfl, rfl, realm, closed.handed, roots.queued, roots.errors, closed.closed, ?_, ?_⟩
  · intro a outside
    rw [State.objAt_put, ite_eq_right (show a.region ≠ r from away.region (.obj a) outside)]
  · intro a outside
    rw [State.cellAt_put, ite_eq_right (show a.region ≠ r from away.region (.cell a) outside)]

/-- A private row is never the realm's, so its complement holds every built-in. -/
theorem outsideRealm {r : Nat} (nz : r ≠ 0) (node : HeapNode) (zero : node.addr.region = 0) :
    Outside r node :=
  (outsideRegion_iff r node).mp (by simpa [outsideRegion, zero] using Ne.symm nz)

theorem visiblePut {w : World} {s : State w} {r : Nat} (nz : r ≠ 0)
    (closed : Access [] (Outside r) s) (roots : CheckpointRoots (Outside r) s)
    (heap : Array Obj) (cells : Array Binding) :
    VisibleFrame (Outside r) s (s.put r heap cells) := by
  exact visibleAway ⟨by intro node h; cases node <;> first | exact h | exact h.1,fun _ _ h => h⟩ (outsideRealm nz) closed roots heap cells

open CoreJS.LinkedBehavior.JobObservation

/-- Compare abrupt exits of a linked statement and its replay after a
private allocation. The frame propagates the initial checkpoint roots
through the call, including all newly queued work. -/
theorem observeEffect {R : Addr → Prop} {A : HeapNode → Prop} {G : Nat → Prop} {w : World} {s : State w} {r : Nat} {id : Nat} {effect : M w Flow}
    (away : Away r R A) (realm : ∀ node : HeapNode, node.addr.region = 0 → A node)
    (closed : Access [] A s) (active : Runs G r (id+1))
    (frame : ReachFrame G r R [] A (FlowSafe A)
      effect)
    (heap : Array Obj) (cells : Array Binding)
    (initial : CheckpointRoots A s) (exit : Exit) (obs : Snapshot w) :
    let run := inRegion id effect
    Observes (Res.abruptAs (run s)) exit obs ↔
      Observes (Res.abruptAs (run (s.put r heap cells))) exit obs := by
  have access := closed.withRegion (id+1)
  have graph := frame.accessible _ access active
  have roots := frame.checkpoint _ access active ⟨initial.queued, initial.errors⟩
  have atRow := frame.framesAt _ access active
  dsimp only
  rw [atRow.inRegion_replace, inRegion_result]
  cases h : effect {s with region := id+1} with
  | throw v t =>
    rw [h] at graph roots
    have same := (visibleAway ⟨away.region,fun _ _ h => h⟩ realm graph.2 roots heap cells).snapshot_eq graph.1
    simp only [Res.put, Res.abruptAs, Observes, same]
  | unknown why t =>
    rw [h] at graph roots
    have same := (visibleAway ⟨away.region,fun _ _ h => h⟩ realm graph roots heap cells).snapshot_eq
      (show SafeVal A .undef by simp [SafeVal, Val.nodes])
    simp only [Res.put, Res.abruptAs, Observes, same]
  | _ => rfl

theorem observeAway {R : Addr → Prop} {A : HeapNode → Prop} {G : Nat → Prop} {w : World} {s : State w} {r : Nat} {u : LinkedUnit}
    (away : Away r R A) (realm : ∀ node : HeapNode, node.addr.region = 0 → A node)
    (closed : Access [] A s) (active : Runs G r (u.id+1)) (n : Nat)
    (frame : ReachFrame G r R [] A (FlowSafe A)
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow))
    (heap : Array Obj) (cells : Array Binding)
    (initial : CheckpointRoots A s) (exit : Exit) (obs : Snapshot w) :
    let run := inRegion u.id (Machine.execStmt (n+2) u.env u.stmt : M w Flow)
    Observes (Res.abruptAs (run s)) exit obs ↔
      Observes (Res.abruptAs (run (s.put r heap cells))) exit obs := by
  exact observeEffect away realm closed active frame heap cells initial exit obs

theorem observePut {w : World} {s : State w} {r : Nat} {u : LinkedUnit}
    (nz : r ≠ 0) (closed : Access [] (Outside r) s) (ok : safe r u) (n : Nat)
    (heap : Array Obj) (cells : Array Binding)
    (initial : CheckpointRoots (Outside r) s) (exit : Exit) (obs : Snapshot w) :
    let run := inRegion u.id (Machine.execStmt (n+2) u.env u.stmt : M w Flow)
    Observes (Res.abruptAs (run s)) exit obs ↔
      Observes (Res.abruptAs (run (s.put r heap cells))) exit obs := by
  have frame := statementFrame (w := w) nz ok n
  have active : Runs (fun _ => True) r (u.id+1) := by
    simp only [safe, Bool.and_eq_true, bne_iff_ne] at ok
    exact ⟨ok.1.1, trivial⟩
  exact observeAway ⟨by intro node h; cases node <;> first | exact h | exact h.1,fun _ _ h => h⟩ (outsideRealm nz) closed active n frame
    heap cells initial exit obs

end Debundle.Checker.MachinePrivateReset

end
