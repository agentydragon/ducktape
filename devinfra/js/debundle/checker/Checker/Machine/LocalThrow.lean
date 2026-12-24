module

public import Checker.Machine.Checkpoint
public import Checker.Machine.Exchange
public import EsmSplit.CoreJS.AbruptRegion
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.Modules.EntryExports
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace Debundle.Checker.MachineLocalThrow

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine JobObservation

/-- A bare call with the boolean literal argument from the writer fixture.
Retain the actual allocation region and the scheduled suffix. -/
structure Site {p w d} (link : CheckedLink p w d) (fuel id : Nat) where
  pre : List LinkedUnit
  tail : List LinkedUnit
  env : Env
  name : Name
  arg : Bool
  before : State w
  fn : Addr
  split : unitsOf link.linked = pre ++ (id, .expr (.call (.var name) [.bool arg]), env) :: tail
  ran : Machine.runUnits fuel pre link.ready = .ok () before
  read : readVar env name {before with region := id+1} = .ok (.obj fn) {before with region := id+1}

def locate {p w d} (link : CheckedLink p w d) (fuel id : Nat) : Except String (Site link fuel id) := do
  let units := unitsOf link.linked
  let some i := units.findIdx? (·.id == id) | throw "missing writer unit"
  match part : units.drop i with
  | (actual, .expr (.call (.var name) [.bool arg]), env) :: tail =>
    if same : actual = id then
      match ran : Machine.runUnits fuel (units.take i) link.ready with
      | .ok () before =>
        let s := {before with region := id+1}
        match binding : env.vars.lookup name with
        | some a =>
          match live : s.cellAt a with
          | some ⟨some (.obj address), _⟩ =>
            have hit : readVar env name s = .ok (.obj address) s := by
              simp only [readVar, binding, M.bind_apply, getState, live]; rfl
            return ⟨units.take i, tail, env, name, arg, before, address,
              (List.take_append_drop i units).symm.trans (congrArg (units.take i ++ ·) (part.trans (by rw [same]))), ran, hit⟩
          | _ => throw "uninitialized writer"
        | none => throw "missing writer binding"
      | _ => throw "writer prefix did not complete"
    else throw "incorrect writer unit"
  | _ => throw "expected a local writer call"

variable {p r : Program} {w : World} {d : Display} {id n : Nat} {link : CheckedLink p w d}

def Site.start (site : Site link (n+14) id) : State w := {site.before with region := id+1}

/-- The throw exits the expression statement before running any suffix
or job drain. The call has exactly ten fewer ticks than the statement. -/
theorem Site.threw (site : Site link (n+14) id) {err : Val} {t : State w}
    (reply : Machine.call (n+4) (.obj site.fn) .undef [.bool site.arg] site.start = .throw err t) :
    beforeJobs w d (n+14) p = .throw err t := by
  have step : Machine.execStmt (n+14) site.env (.expr (.call (.var site.name) [.bool site.arg])) site.start =
      .throw err t := by
    let stack := [Frame.exprStmt]
    change ((Next.over (.callCallee site.env [.bool site.arg] :: stack) <$> guarded
      (do give (.val (← readVar site.env site.name)))) >>= Machine.run (n+11) >>= Ret.flow?) site.start = _
    have read := site.read
    change readVar site.env site.name site.start = _ at read
    simp only [M.bind_apply, map_eq_pure_bind, guarded, attempt, read]
    change ((Next.over stack <$> guarded (do give (.val (← Machine.call (n+4)
      (.obj site.fn) .undef [.bool site.arg])))) >>= Machine.run (n+4) >>= Ret.flow?) site.start = _
    simp only [M.bind_apply, map_eq_pure_bind, guarded, attempt, reply]
    rfl
  simp only [beforeJobs, M.bind_apply, link.equation, site.split, MachineExchange.append, site.ran,
    Machine.runUnits, inRegion_result]
  unfold Site.start at step
  rw [step]

/-- Check the post-call graph, including jobs queued by the writer. A row
can be hidden only if the handed, exported, operand, exception and queued
roots remain outside it and all edges from outside stay outside. -/
def envelope? {w : World} (s : State w) (q : Nat) (err : Val) (operands : List Val)
    (exports : List (Option Addr)) : Option (PLift (snapshot (s.put q #[] #[]) err = snapshot s err)) := do
  let .isFalse nonzero := decEq q 0 | none
  let allowed := fun (n : HeapNode) => n.addr.region != q
  if closed : accessOk s exports allowed then
    if vis : err.nodes.all allowed then
      if jobs : s.jobs.all (fun j => j.nodes.all allowed) then
        guard (operands.all (fun v => v.nodes.all allowed))
        let A := fun n => allowed n = true
        have realm (node : HeapNode) (zero : node.addr.region = 0) : A node := by
          exact bne_iff_ne.mpr fun eq => nonzero (eq.symm.trans zero)
        have away (node : HeapNode) (h : A node) : node.addr.region ≠ q := by simpa [A, allowed] using h
        have access : Access exports A s := accessOk_sound closed
        have held := view_put (access.withCells (other := []) (by simp)) realm (List.all_eq_true.mp vis)
          away (#[] : Array Obj) (#[] : Array CoreJS.Binding)
        have kept := retainedView_eraseRow (A := A)
          (by simpa only [Array.all_eq_true_iff_forall_mem, List.all_eq_true] using jobs) access.closed away
        return ⟨by simp only [snapshot, held, kept]; rfl⟩
  none

def publicRoots (linked : List (CoreJS.Module × Env)) : Except String (List (Option Addr)) := do
  let bindings ← linked.mapM fun (m, _) => EntryExports.resolve m.name linked
  return bindings.flatten.map fun (_, a) => some a

structure Pair (p r : Program) (w : World) (d : Display) (fuel : Nat) (hidden : Addr) where
  err : Val
  early : State w
  late : State w
  first : beforeJobs w d fuel p = .throw err early
  second : beforeJobs w d fuel r = .throw err late
  replay : early = late.assign hidden (.bool true)
  observed : snapshot early err = snapshot late err
  dispatch : ∃ (fn : Addr) (arg : Bool) (entry : State w),
    Machine.call (fuel-10) (.obj fn) .undef [.bool arg] (entry.assign hidden (.bool true)) = .throw err early ∧
    Machine.call (fuel-10) (.obj fn) .undef [.bool arg] entry = .throw err late

theorem Pair.programs {fuel hidden} (hit : Pair p r w d fuel hidden) :
    Machine.runProgram w d fuel p = .throw hit.err hit.early ∧
    Machine.runProgram w d fuel r = .throw hit.err hit.late := by
  rw [MachineCheckpoint.finish, MachineCheckpoint.finish, hit.first, hit.second]
  exact ⟨rfl, rfl⟩

theorem Pair.publicCell {fuel hidden} (hit : Pair p r w d fuel hidden) {cell : Addr} (away : cell ≠ hidden) :
    hit.early.cellAt cell = hit.late.cellAt cell := by
  rw [hit.replay, State.cellAt_assign_other _ _ _ _ away]

/-- Compare the two dispatches in their actual reached states. No complete
program or suffix is evaluated by this check. -/
def check (links : CheckedProbePair p r) (w : World) [DecidableEq w.σ] (d : Display)
    (n id : Nat) (hidden : Addr) : Except String (Pair p r w d (n+14) hidden) := do
  let a ← locate (links.before.forWorld w d) (n+14) id
  let b ← locate (links.after.forWorld w d) (n+14) id
  let .isTrue sameCall := (inferInstance : Decidable (a.fn = b.fn ∧ a.arg = b.arg))
    | throw "different writer or argument"
  let some ⟨entry⟩ := StateMatch.state a.start (b.start.assign hidden (.bool true)) | throw "writer entry differs"
  match l : Machine.call (n+4) (.obj a.fn) .undef [.bool a.arg] a.start,
        h : Machine.call (n+4) (.obj b.fn) .undef [.bool b.arg] b.start with
  | .throw x s, .throw y t =>
    if same : x = y then
      let some ⟨patched⟩ := StateMatch.state s (t.assign hidden (.bool true)) | throw "public throw state differs"
      let operands : List Val := [.obj b.fn, .bool b.arg]
      let some ⟨left⟩ := envelope? s hidden.region x operands (← publicRoots links.before.linked)
        | throw "writer exposes private storage on the original throw"
      let some ⟨right⟩ := envelope? t hidden.region x operands (← publicRoots links.after.linked)
        | throw "writer exposes private storage on the candidate throw"
      let some ⟨erased⟩ := StateMatch.state (s.put hidden.region #[] #[]) (t.put hidden.region #[] #[])
        | throw "different projected throw state"
      have fuel : n+14-10 = n+4 := by omega
      return ⟨x, s, t, a.threw l, same.symm ▸ b.threw h, patched,
        left.symm.trans ((congrArg (fun u => snapshot u x) erased).trans right), b.fn, b.arg, b.start, by
          simpa only [fuel, ← sameCall.1, ← sameCall.2, ← entry] using l, by simpa only [fuel, same] using h⟩
    else throw "different exceptions"
  | _, _ => throw "writer did not throw in both schedules"

end Debundle.Checker.MachineLocalThrow

end
