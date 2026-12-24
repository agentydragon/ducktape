module

public import Checker.IsolatedInitializer
public import Checker.Machine.Exchange
public import Checker.Machine.Object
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

theorem privateFrame {w : World} {r : Nat} {u : LinkedUnit}
    (nz : r ≠ 0) (other : u.id+1 ≠ r)
    (roots : (u.env.capture u.stmt.free).nodes.all (reachable u))
    (supported : MachineScope.supported u.stmt) (n : Nat) :
    ReachFrame (Region u) r (fun _ => False) [] (Within u) (FlowSafe (Within u))
      (Machine.execStmt (n+2) u.env u.stmt : M w Flow) :=
  privateFrameWith (withinAway nz other) roots supported n

theorem keptPrivateFromAccess {w : World} {s t : State w} {r : Nat} {u : LinkedUnit} {f : Flow}
    (nz : r ≠ 0) (other : u.id+1 ≠ r)
    (closed : Access [] (Within u) s)
    (roots : (u.env.capture u.stmt.free).nodes.all (reachable u))
    (supported : MachineScope.supported u.stmt) (n : Nat)
    (ran : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t) :
    IsolatedInitializer.Kept r s t := by
  have frame := privateFrame (w := w) nz other roots supported n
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

/-- A normal return must keep the entire state. An allocating initializer
local to its own row can move to either side of the framed statement. -/
theorem normalSwap {w : World} {u v : LinkedUnit} {n : Nat}
    (ok : safe (v.id+1) u)
    (loc : Local (v.id+1) (fun _ => False) (Machine.execStmt (n+2) v.env v.stmt : M w Flow)) :
    let run := fun (row : LinkedUnit) => inRegion row.id (Machine.execStmt (n+2) row.env row.stmt : M w Flow)
    let closed := Access [] (Outside (v.id+1)) (W := w)
    CommuteOn closed (run u) (run v) ∧ CommuteOn closed (run v) (run u) := by
  have frame := statementFrame (w := w) (Nat.succ_ne_zero _) ok n
  have away : u.id+1 ≠ v.id+1 := by
    simp only [safe, Bool.and_eq_true, bne_iff_ne] at ok
    exact ok.1.1
  have atRow : ∀ s : State w, Access [] (Outside (v.id+1)) s →
      FramesAt (v.id+1) (fun _ => False) (Machine.execStmt (n+2) u.env u.stmt)
        {s with region := u.id+1} :=
    fun _ access => frame.framesAt _ (access.withRegion _) ⟨away, trivial⟩
  exact ⟨frame_local_inRegion_commuteOn loc atRow, local_frame_inRegion_commuteOn loc atRow⟩

def literalFields? (r : Nat) (env : Env) : (ps : List PropDef) →
    Option (PLift (∀ w, MachineRegion.Fields w r (fun _ => False) env ps))
  | [] => some ⟨fun _ => MachineRegion.Fields.nil⟩
  | .init k e :: ps => do
    let ⟨_,key⟩ ← k.literalValue?.attach
    let ⟨_,value⟩ ← e.literalValue?.attach
    let ⟨rest⟩ ← literalFields? r env ps
    return ⟨fun w => MachineRegion.Fields.init (MachineRegion.Operand.literal key)
      (MachineRegion.Operand.literal value) (rest w)⟩
  | _ => none

/-- A literal or a record of literal fields can allocate and initialize
its own binding without reading a peer's cells. -/
def ownDeclaration? : (u : LinkedUnit) →
    Option (PLift (∀ w n, Local (u.id+1) (fun _ => False)
      (Machine.execStmt n u.env u.stmt : M w Flow)))
  | (i, .decl k x e, env) => do
    if own : LinkedBehavior.inRegion (i+1) env x then
      let operand : Option (PLift (∀ w, MachineRegion.Operand w (i+1) (fun _ => False) env e)) := do
        match shape : e with
        | .func f => return ⟨fun _ => shape ▸ MachineRegion.Operand.func f⟩
        | .regexp data => return ⟨fun _ => shape ▸ MachineRegion.Operand.regexp data⟩
        | .obj ps =>
          let ⟨fields⟩ ← literalFields? (i+1) env ps
          return ⟨fun w => shape ▸ MachineRegion.Operand.record (fields w)⟩
        | _ =>
          let ⟨_,lit⟩ ← e.literalValue?.attach
          return ⟨fun _ => MachineRegion.Operand.literal lit⟩
      let ⟨rhs⟩ ← operand
      return ⟨fun w => MachineRegion.declaration (rhs w) (fun _ hit => inRegion_owns own hit) k⟩
    else none
  | _ => none

private theorem returned {w : World} {cell : Addr} {u : LinkedUnit} {s t : State w} {f : Flow}
    (nz : cell.region ≠ 0) (closed : Access [] (Outside cell.region) s)
    (ok : safe cell.region u) (n : Nat)
    (run : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t) :
    Access [] (Outside cell.region) t ∧ t.cellAt cell = s.cellAt cell ∧ t.region = 0 := by
  have frame := statementFrame (w := w) nz ok n
  have outside : u.id+1 ≠ cell.region := by
    simp only [safe, Bool.and_eq_true, bne_iff_ne] at ok
    exact ok.1.1
  obtain ⟨v, ran, rfl⟩ := inRegion_ok_state run
  have access := closed.withRegion (u.id+1)
  have active : Runs (fun _ => True) cell.region (u.id+1) := ⟨outside, trivial⟩
  have graph := frame.accessible _ access active
  have keep := ((frame.framesAt _ access active).replayAssign cell .undef).2
  rw [ran] at graph keep
  exact ⟨graph.2.withRegion 0, keep, rfl⟩

/-- Only normal returns reach the next row or a delayed reset. This
induction carries the complete private binding and the reachable roots. -/
theorem reached {w : World} {cell : Addr} {s t : State w} (us : List LinkedUnit)
    (nz : cell.region ≠ 0) (ready : MachineExchange.ResetAt cell s)
    (access : Access [] (Outside cell.region) s) (ok : us.all (safe cell.region)) (n : Nat)
    (hit : Machine.runUnits (n+2) us s = .ok () t) :
    MachineExchange.ResetAt cell t ∧ Access [] (Outside cell.region) t := by
  induction us generalizing s with
  | nil => cases hit; exact ⟨ready, access⟩
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.all_cons, Bool.and_eq_true] at ok
    obtain ⟨f, v, head, tail⟩ := bind_ok hit
    obtain ⟨next, kept, root⟩ := returned (u := (id, stmt, env)) nz access ok.1 n head
    exact ih ⟨root, kept.trans ready.2⟩ next ok.2 tail

/-- A completed common literal declaration has already spent the four
ticks required by the reset. Shorter runs never reach the exchange. -/
def enough? (pre : List LinkedUnit) : Option (PLift (∀ (w : World) n (s t : State w),
    Machine.runUnits (n+2) pre s = .ok () t → 4 ≤ n+2)) := do
  match shape : pre with
  | [] => none
  | u :: tail => do
    let write ← MachineExchange.write? u
    return ⟨by
      intro w n s t hit
      rw [shape] at hit
      by_cases short : n < 2
      case neg => omega
      have eq := write.budget w n s
      rw [ite_eq_left short] at eq
      obtain ⟨id, stmt, env⟩ := u
      change inRegion id (Machine.execStmt (n+2) env stmt) s = .fuel at eq
      simp only [Machine.runUnits, M.bind_apply, eq] at hit
      cases hit⟩

/-- At two ticks the declaration has not read the callee. At three it
reads the live binding, but has no tick left to dispatch or enter a job. -/
theorem nullaryShort {w : World} {env : Env} {f : Name} {src : Addr} {v : Val} {mutable : Bool}
    (id : Nat) (x : Name) (s : State w) (linked : env.vars.lookup f = some src)
    (live : s.cellAt src = some ⟨some v, mutable⟩) (n : Nat) (low : n+2 < 4) :
    Machine.runUnits (n+2) [(id, .decl .const x (.call (.var f) []), env)] s = .fuel := by
  have read : readVar env f {s with region := id+1} = .ok v {s with region := id+1} := by
    change s.cellAt src = _ at live
    have stored : ({s with region := id+1} : State w).cellAt src = _ := live
    simp only [readVar, linked, M.bind_apply, getState, stored]
    rfl
  have step : Machine.execStmt (n+2) env (.decl .const x (.call (.var f) []))
      {s with region := id+1} = .fuel := by
    match n with
    | 0 => rfl
    | 1 =>
      change ((Next.over [.callCallee env [], .declStmt env .const x] <$>
        guarded (do give (.val (← readVar env f)))) >>= Machine.run 0 >>= Ret.flow?) _ = _
      rw [M.bind_apply, M.bind_apply, SharedPrefix.value_ok read]
      rfl
    | k+2 => omega
  simp only [Machine.runUnits, M.bind_apply, inRegion_result, step]

/-- A global call must enter the argument list of the global reference
before it can observe the host. No host premise is needed at this cut. -/
private theorem globalShort {w : World} (id : Nat) (env : Env) (k : DeclKind) (x f : Name)
    (args : List Expr) (s : State w) (n : Nat) (low : n+2 < 4) :
    inRegion id (Machine.execStmt (n+2) env (.decl k x (.call (.prim (.globalRef f) []) args))) s = .fuel := by
  match n with
  | 0 | 1 => rfl
  | n+2 => omega

abbrev Short (ready : State World.probe) (pre : List LinkedUnit) (peer : LinkedUnit) :=
  ∀ w d n mid, Machine.runUnits (n+2) pre (linkState w d ready) = .ok () mid →
    n+2 < 4 → Machine.runUnits (n+2) [peer] mid = .fuel

def short? (ready : State World.probe) (pre : List LinkedUnit) (peer : LinkedUnit) :
    Option (PLift (Short ready pre peer)) := do
  match hp : pre with
  | [] =>
    match form : peer with
    | (id, .decl k x (.call (.prim (.globalRef f) []) args), env) =>
      return ⟨by
        intro w d n mid hit low
        rw [form]
        simp only [Machine.runUnits, M.bind_apply, globalShort id env k x f args mid n low]⟩
    | (id, .decl .const x (.call (.var f) []), env) =>
      let ⟨src, bound⟩ ← (env.vars.lookup f).attach
      match stored : ready.cellAt src with
      | some ⟨some v, writable⟩ => return ⟨by
          intro w d n mid hit low
          rw [hp] at hit
          cases hit
          rw [form]
          exact nullaryShort id x _ bound (show (linkState w d ready).cellAt src = _ from stored) n low⟩
      | _ => none
    | _ => none
  | (id, .decl k x (.call (.prim (.globalRef f) []) args), env) :: rest =>
    return ⟨by
      intro w d n mid hit low
      rw [hp] at hit
      simp only [Machine.runUnits, M.bind_apply, globalShort id env k x f args (linkState w d ready) n low] at hit
      cases hit⟩
  | (id, .decl kind x (.obj ps), env) :: rest => do
    let budget ← MachineObject.check? ready (id, .decl kind x (.obj ps), env)
    let .isTrue enough := (inferInstance : Decidable (4 ≤ budget.threshold)) | none
    return ⟨by
      intro w d n mid hit low
      have first := budget.run (n+2) w trivial d
      rw [ite_eq_left (Nat.lt_of_lt_of_le low enough)] at first
      change CoreJS.inRegion id (Machine.execStmt (n+2) env (.decl kind x (.obj ps))) _ = .fuel at first
      rw [hp] at hit
      simp only [Machine.runUnits, M.bind_apply, first] at hit
      cases hit⟩
  | _ :: _ =>
    let ⟨enough⟩ ← enough? pre
    return ⟨fun w d n mid hit low => (Nat.not_lt.mpr (enough w n _ mid hit) low).elim⟩

abbrev PairRuns (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  ∀ w d n mid, Machine.runUnits (n+2) pre (linkState w d ready) = .ok () mid →
    Machine.runUnits (n+2) [a,b] mid = Machine.runUnits (n+2) [b,a] mid

/-- Prove one orientation once. Neither the low-budget check nor the frame
executes the callback to infer its behavior. -/
def resetFirst? (ready : State World.probe) (pre : List LinkedUnit) (id : Nat) (x : Name)
    (env : Env) (peer : LinkedUnit) :
    Option (PLift (PairRuns ready pre (id, .decl .var x .undef, env) peer)) := do
  let ⟨cell, bound⟩ ← (env.vars.lookup x).attach
  let ⟨short⟩ ← short? ready pre peer
  if h : cell.region ≠ 0 ∧ MachineExchange.ResetAt cell ready ∧
      accessOk ready [] (outsideRegion cell.region) ∧ pre.all (safe cell.region) ∧ safe cell.region peer then
    return ⟨by
      intro w d n mid hit
      obtain ⟨atReset, closed⟩ := reached pre h.1 (s := linkState w d ready) ⟨h.2.1.1, h.2.1.2⟩
        (accessOk_outsideRegion (s := linkState w d ready) h.2.2.1) h.2.2.2.1 n hit
      apply MachineExchange.commuteReset id (n+2) [peer] bound atReset (short w d n mid hit)
      intro t normal
      exact (reached [peer] h.1 atReset closed (by simpa using h.2.2.2.2) n normal).1⟩
  else none

/-- Use the position in the authored schedule. Moving the reset earlier
needs the symmetric equality at the same prefix, world and budget. -/
def pair? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairRuns ready pre a b)) :=
  match a, b with
  | (id, .decl .var x .undef, env), peer => resetFirst? ready pre id x env peer
  | peer, (id, .decl .var x .undef, env) =>
    (resetFirst? ready pre id x env peer).map fun ⟨eq⟩ =>
      ⟨fun w d n mid hit => (eq w d n mid hit).symm⟩
  | _, _ => none

end Debundle.Checker.MachinePrivateReset

end
