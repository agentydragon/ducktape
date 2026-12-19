module

public import Operations.MachineExchange
public import Operations.MachineObject
public import Operations.MachineScopeCheck
public import EsmSplit.CoreJS.LinkedPivotStructure
public import EsmSplit.CoreJS.MachineCallIsolation

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachinePrivateReset

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

/-- The free bindings and allocation region must both be outside the private
row. Scope agreement lets the machine run in its actual linked environment. -/
def safe (r : Nat) (u : LinkedUnit) : Bool :=
  u.id + 1 != r && (u.env.capture u.stmt.free).nodes.all (outsideRegion r) &&
    MachineScope.supported u.stmt

private theorem returned {w : World} {cell : Addr} {u : LinkedUnit} {s t : State w} {f : Flow}
    (nz : cell.region ≠ 0) (closed : Access [] (Outside cell.region) s)
    (ok : safe cell.region u) (n : Nat)
    (run : inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok f t) :
    Access [] (Outside cell.region) t ∧ t.cellAt cell = s.cellAt cell ∧ t.region = 0 := by
  simp only [safe, Bool.and_eq_true, bne_iff_ne, List.all_eq_true] at ok
  let e := u.env.capture u.stmt.free
  have scope := MachineScope.statement (w := w) (Agree.capture u.env u.stmt.free) ok.2 n
  have env : Env.Safe (Outside cell.region) e := fun node mem =>
    (outsideRegion_iff _ _).mp (ok.1.2 node mem)
  have frame := ((outsideRowFrames w nz (n+2)).execute [] (by simp)
    (.stmt e u.stmt, []) ⟨env, savedRoots_nil⟩).bind fun _ h => h.flow_frame
  change ReachFrame _ _ _ _ _ _ (Machine.execStmt (n+2) e u.stmt : M w Flow) at frame
  unfold e at frame
  rw [scope] at frame
  obtain ⟨v, ran, rfl⟩ := inRegion_ok_state run
  have access := closed.withRegion (u.id+1)
  have active : Runs (fun _ => True) cell.region (u.id+1) := ⟨ok.1.1, trivial⟩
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

end EsmSplit.Approaches.Operations.MachinePrivateReset

end
