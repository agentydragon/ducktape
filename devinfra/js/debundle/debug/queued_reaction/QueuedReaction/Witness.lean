module

public import EsmSplit.CoreJS.AbruptRegion
public import EsmSplit.CoreJS.Observation.JobObservation
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Footprint.Reachability
public import EsmSplit.CoreJS.VisibleFrame

@[expose] public section

namespace QueuedReaction

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

-- All allocations and reads are in the local region.
attribute [local cbv_opaque] builtins

/-! The body of `async () => { await live; return live }` suspends on the
initial false. A synchronous assignment then changes the captured cell. -/

def live : Addr := ⟨1, 0⟩
def promise : Addr := ⟨1, 0⟩
def handler : Addr := ⟨1, 2⟩
def scope : Env := ⟨[("live", live)], .undef, none⟩
def rest := [Stmt.ret (.var "live")]
def body := Stmt.expr (.prim (.await .discard) [.var "live"]) :: rest
def reader := Func.mk (.fixed "") .asyncArrow false [] body
def frames (env : Env) : List Machine.Frame := [.exprStmt, .stmtsRest env rest]
def continuation (env : Env) (outer : Addr) (rejected : Bool) : Obj :=
  { proto := some functionProto, props := [], code := some (.awaitContinuation (frames env) outer rejected) }
def reaction := Job.reaction .fulfill none (some (.obj handler)) (.bool false)

def start : State World.probe :=
  { initialState World.probe 1 [] with
    region := 1
    heap := #[builtins, #[AsyncPrefix.pendingObject promiseProto]]
    cells := #[#[], #[⟨some (.bool false), true⟩]] }

/-- Use the real Await allocator for both handlers and the fulfilled promise. -/
def waiting : State World.probe :=
  (match Machine.asyncActivation (Machine.call 4) (Machine.run 4) promise (.stmts scope body, []) start with
   | .ok _ s => some s
   | _ => none).get (by rfl)

def afterWrite (flag : Bool) := waiting.assign live (.bool flag)

/-- Enter the real async function with a freshly declared live cell. -/
def invoke : M World.probe Val := do
  let env ← declare ⟨[], .undef, none⟩ [("live", ⟨some (.bool false), true⟩)]
  Machine.suspendingLocalCall (Machine.call 4) (Machine.run 4) reader (env.capture reader.closes) .undef []

theorem suspends (flag : Bool) :
    invoke { initialState World.probe 1 [] with region := 1 } = .ok (.obj promise) waiting ∧
    Machine.run 4 (.stmts scope body, []) start = .ok (.paused (.bool false) (frames scope)) start ∧
    writeVar scope "live" (.bool flag) waiting = .ok () (afterWrite flag) := by
  exact ⟨rfl, rfl, rfl⟩

/-- Execute just the saved return in the fulfillment handler's scope.
This neither runs a job nor settles the outer promise. -/
theorem saved_read (flag : Bool) :
    (afterWrite flag).jobs = #[reaction] ∧
    (afterWrite flag).objAt handler = some (continuation scope promise false) ∧
    Machine.run 8 (.ret (.val (.bool false)), frames scope) (afterWrite flag) =
      .ok (.flow (.ret (.bool flag))) (afterWrite flag) := by
  exact ⟨rfl, rfl, rfl⟩

private theorem realm (flag : Bool) : Access [] (fun node => node.addr.region = 0) (afterWrite flag) :=
  realm_access rfl rfl rfl

/-- Neither an engine error nor a thrown primitive exposes the capture
through the synchronous observer. It sees the realm, which the write
leaves alone. There are no handed objects. -/
private theorem hidden (flag : Bool) (v : Val) (noRoot : v.nodes = []) :
    View (afterWrite flag) v = View waiting v := by
  refine view_congr (realm flag) (fun _ zero => zero) (by simp [SafeVal, noRoot]) rfl fun node zero => ?_
  cases node with
  | obj a => rfl
  | cell a =>
    have other : a ≠ live := by rintro rfl; cases zero
    exact congrArg (Option.map Sum.inr) (State.cellAt_assign_other waiting live (.bool flag) a other)

/-- The pointer in the queued job leads to the resume handler, which
retains the binding through its environment. -/
theorem retained_cell (flag : Bool) :
    retainedView (afterWrite flag) (.cell live) = some (.inr ⟨some (.bool flag), true⟩) := by
  exact snapshot_pendingCell (s := afterWrite flag) (kind := .fulfill) (capability := none)
    (handler := handler) (arg := .bool false) (frames := frames scope) (promise := promise)
    (rejected := false) (frame := .stmtsRest scope rest)
    (by rw [(saved_read flag).1]; simp [reaction]) (saved_read flag).2.1 rfl
    (by simp [frames]) (by simp [Frame.nodes, Env.nodes, scope]) rfl .undef

theorem stale_capture (v : Val) (noRoot : v.nodes = []) :
    (afterWrite true).out = (afterWrite false).out ∧
    (afterWrite true).world = (afterWrite false).world ∧
    (afterWrite true).jobs = (afterWrite false).jobs ∧
    View (afterWrite true) v = View (afterWrite false) v ∧
    snapshot (afterWrite true) v ≠ snapshot (afterWrite false) v := by
  refine ⟨rfl, rfl, rfl, (hidden true v noRoot).trans (hidden false v noRoot).symm, ?_⟩
  intro eq
  have same := congrFun (congrArg Snapshot.retained eq) (.cell live)
  change retainedView _ _ = retainedView _ _ at same
  rw [retained_cell, retained_cell] at same
  cases same

def tailUnit (stmt : Stmt) : List LinkedUnit := [(0, stmt, scope)]
def user := Stmt.throw (.str "stop")
def engine := Stmt.expr (.var "missing")
def unresolved := Stmt.expr (.prim (.unresolvedImport (some "main") "../missing.mjs") [])
def failure := Val.error .reference "missing is not defined"

/-- At either abrupt exit, the observation for the write cannot also
describe the run that left the cell false. -/
theorem changed_exit :
    ¬ Observes (.throw (.str "stop") (afterWrite false)) (.user (.str "stop"))
      (snapshot (afterWrite true) (.str "stop")) ∧
    ¬ Observes (.throw failure (afterWrite false)) .stop (snapshot (afterWrite true) failure) := by
  exact ⟨fun h => (stale_capture (.str "stop") rfl).2.2.2.2 h.2.symm,
    fun h => (stale_capture failure rfl).2.2.2.2 h.2.symm⟩

private theorem pending (flag : Bool) : (afterWrite flag).jobs ≠ #[] := by
  rw [(saved_read flag).1]
  simp

/-- The throws happen. It is the pending job that excludes them from
the two old observers. Both have a queue-aware observation. -/
theorem abrupt (flag : Bool) (out : Array String) (world : Host World.probe)
    (view : HeapNode → Option (Obj ⊕ Binding)) :
    let s := afterWrite flag
    Machine.runUnits 8 (tailUnit user) s = .throw (.str "stop") s ∧
    Machine.runUnits 8 (tailUnit engine) s = .throw failure s ∧
    ¬ (∃ t, Machine.runUnits 8 (tailUnit user) s = .throw (.str "stop") t ∧
      t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t (.str "stop") = view) ∧
    ¬ (Machine.runUnits 8 (tailUnit engine) s).StopsWith out world view ∧
    Observes (Machine.runUnits 8 (tailUnit user) s) (.user (.str "stop")) (snapshot s (.str "stop")) ∧
    Observes (Machine.runUnits 8 (tailUnit engine) s) .stop (snapshot s failure) := by
  have thrown : Machine.runUnits 8 (tailUnit user) (afterWrite flag) = .throw (.str "stop") (afterWrite flag) := rfl
  have error : Machine.runUnits 8 (tailUnit engine) (afterWrite flag) = .throw failure (afterWrite flag) := by cbv
  dsimp only
  refine ⟨thrown, error, ?_, ?_, ?_, ?_⟩
  · rintro ⟨s, run, _, _, empty, _⟩
    rw [thrown] at run
    cases run
    exact pending flag empty
  · rw [error]
    rintro (⟨_, _, eq, _⟩ | ⟨_, _, _, eq, _, _, empty, _⟩) <;> cases eq
    exact pending flag empty
  · rw [thrown]; exact ⟨rfl, rfl⟩
  · rw [error]; exact ⟨rfl, rfl⟩

/-- A model stop exposes the same synchronous prefix for both writes.
Normal completion preserves the differing cell and the pending job. -/
theorem other_exits (flag : Bool) :
    let s := afterWrite flag
    (Machine.runUnits 8 (tailUnit unresolved) s).StopsWith #[] start.world (View waiting .undef) ∧
    Machine.runUnits 8 (tailUnit (.expr .undef)) s = .ok () { s with region := 0 } ∧
    s.cellAt live = some ⟨some (.bool flag), true⟩ ∧ s.jobs = #[reaction] := by
  refine ⟨.inl ⟨.model "unresolved dynamic import ../missing.mjs from main", afterWrite flag,
    ?_, rfl, rfl, hidden flag .undef rfl⟩, rfl, rfl, (saved_read flag).1⟩
  cbv

/-- At the unresolved import, erasing the activation row loses a queued
capture without changing the legacy stop, even though the FIFO is identical. -/
theorem erase_saved_stop (flag : Bool) :
    let s := afterWrite flag
    let run := Machine.runUnits 8 (tailUnit unresolved) s
    run.StopsWith #[] start.world (View waiting .undef) ∧
      (run.put 1 #[] #[]).StopsWith #[] start.world (View waiting .undef) ∧
      (s.put 1 #[] #[]).jobs = #[reaction] ∧
      retainedView (s.put 1 #[] #[]) (.cell live) ≠ retainedView s (.cell live) := by
  let s := afterWrite flag
  have run : Machine.runUnits 8 (tailUnit unresolved) s =
      .unknown (.model "unresolved dynamic import ../missing.mjs from main") s := by cbv
  have hiddenRow := view_put (v := .undef) (r := 1) (realm flag) (fun _ zero => zero) (by simp [SafeVal, Val.nodes])
    (fun _ zero one => by omega) #[] #[]
  have gone : (s.put 1 #[] #[]).cellAt live = none := rfl
  refine ⟨(other_exits flag).1, .inl ⟨_, s.put 1 #[] #[], by rw [run]; rfl, rfl, rfl,
    hiddenRow.trans (hidden flag .undef rfl)⟩, (saved_read flag).1, ?_⟩
  have erased : retainedView (s.put 1 #[] #[]) (.cell live) = none := by
    unfold retainedView
    simp [content, gone]
  rw [erased, retained_cell]
  simp

/-- Swapping two pending jobs preserves every heap path from their
roots. Even identical retained views cannot justify a different FIFO. -/
theorem reorder {W : World} (s : State W) (a b : Job) (different : a ≠ b) (v : Val) :
    let left := { s with jobs := s.jobs ++ #[a, b] }
    let right := { s with jobs := s.jobs ++ #[b, a] }
    enqueueJobs [a, b] s = .ok () left ∧
    (enqueueJob a >>= fun _ => enqueueJob b) s = .ok () left ∧
    enqueueJobs [b, a] s = .ok () right ∧
    retainedView left = retainedView right ∧ snapshot left v ≠ snapshot right v := by
  have swap (x y : Job) {node}
      (h : Retained { s with jobs := s.jobs ++ #[x, y] } node) :
      Retained { s with jobs := s.jobs ++ #[y, x] } node := by
    induction h with
    | root mem ptr =>
      apply Retained.root _ ptr
      simpa [or_comm, or_left_comm, or_assoc] using mem
    | edge _ e ih =>
      apply ih.edge
      cases e with
      | obj found ptr => exact .obj found ptr
      | cell found ptr => exact .cell found ptr
  dsimp only
  refine ⟨rfl, ?_, rfl, ?_, ?_⟩
  · simp only [M.bind_apply, enqueueJob, Array.push_eq_append, Array.append_assoc]
    rfl
  · exact retainedView_congr (fun _ => ⟨swap a b, swap b a⟩) (fun _ _ => rfl)
  · intro eq
    have fifo : s.jobs ++ #[a, b] = s.jobs ++ #[b, a] := congrArg Snapshot.jobs eq
    have first := congrArg (fun jobs => jobs[s.jobs.size]?) fifo
    exact different (by simpa [Array.getElem?_append] using first)

end QueuedReaction

end
