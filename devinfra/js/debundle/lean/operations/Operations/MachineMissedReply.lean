module

public import Operations.Schedule
public import Operations.OrderedExecution
public import Operations.MachineSites
public import EsmSplit.CoreJS.MachineJob

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineMissedReply

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {d : Display} {n : Nat} {result : Addr}
  {chosen : Bool} {v v' : Val}

def lastRead (reply binding target : Name) : CoreJS.Stmt :=
  .decl .const target (.cond (.var reply) (.var binding) (.bool false))

open CoreJS.Machine in
private theorem selectBranch {raw : Val} {chosen : Bool} (truth : toBoolean raw w.hostObject = .ok chosen)
    (env : Env) (yes no : Expr) (k : List Frame) (n : Nat) :
    (Machine.run (n+1) (.ret (.val raw), .condTest env yes no :: k) : M w Ret) =
      Machine.run n (.expr env (if chosen then yes else no), k) := by
  change ((Next.over k <$> guarded (do
    if ← lift (toBoolean raw w.hostObject) then pure (.expr env yes, []) else pure (.expr env no, []))) >>=
    Machine.run n) = _
  rw [truth]
  cases chosen <;> rfl

private theorem readInRegion {env : Env} {x : Name} {s : State w} {v : Val}
    (ok : readVar env x s = .ok v s) (region : Nat) :
    readVar env x {s with region} = .ok v {s with region} := by
  cases addr : env.vars.lookup x with
  | none => simp [readVar, addr, throwErr, throwVal] at ok
  | some a =>
    have same : ({s with region} : State w).cellAt a = s.cellAt a := rfl
    cases cell : s.cellAt a with
    | none =>
      cases realm : w.errorRealm <;>
        simp [readVar, addr, M.bind_apply, getState, cell, realm, unknown, throwErr, throwVal] at ok
    | some b =>
      obtain ⟨value, mutable⟩ := b
      cases value <;> simp [readVar, addr, M.bind_apply, getState, cell, pure] at ok
      simp [readVar, addr, M.bind_apply, getState, same, cell, pure, ok]

open CoreJS.Machine in
private theorem conditional {s : State w} {env : Env} {test binding target : Name} {raw : Val}
    (answer : readVar env test s = .ok raw s) (truth : toBoolean raw w.hostObject = .ok chosen)
    (read : readVar env binding s = .ok v s) (address : env.vars.lookup target = some result) :
    Machine.execStmt (n+8) env (lastRead test binding target) s =
      .ok .normal (s.assign result (if chosen then v else .bool false)) := by
  let k := [Frame.declStmt env .const target]
  let branch := Frame.condTest env (.var binding) (.bool false)
  change (((Next.over (branch :: k) <$> guarded (do give (.val (← readVar env test)))) >>=
    Machine.run (n+5) >>= Ret.flow?) s) = _
  simp only [M.bind_apply, MachineSites.read_ok answer]
  rw [selectBranch truth]
  cases chosen with
  | false =>
    exact (congrFun (MachineSites.finish (w := w) env target (.bool false) n) s).trans (by
      simp only [initVar, address]
      rfl)
  | true =>
    change (((Next.over k <$> guarded (do give (.val (← readVar env binding)))) >>=
      Machine.run (n+3) >>= Ret.flow?) s) = _
    simp only [M.bind_apply, MachineSites.read_ok read]
    exact (congrFun (MachineSites.finish (w := w) env target v n) s).trans (by
      simp only [initVar, address]
      rfl)

/-- The declaration itself preserves all pending jobs and checkpoint errors.
The drain starts in the root region, with just the destination assigned. -/
theorem lastUnit {s : State w} {env : Env} {test binding target : Name} {raw : Val} (id : Nat)
    (answer : readVar env test s = .ok raw s) (truth : toBoolean raw w.hostObject = .ok chosen)
    (read : readVar env binding s = .ok v s) (address : env.vars.lookup target = some result) :
    Machine.runUnits (n+8) [(id, lastRead test binding target, env)] s =
      .ok () {s.assign result (if chosen then v else .bool false) with region := 0} := by
  have step := conditional (n := n) (readInRegion answer (id+1)) truth (readInRegion read (id+1)) address
  simp only [Machine.runUnits, M.bind_apply, inRegion_result, step]
  rfl

/-- Once the prefix has reached the operands, the last declaration only initializes its
result cell. Empty jobs and a clean checkpoint make that exact state final. -/
theorem finishClean {s : State w} {env : Env} {test binding target : Name} {raw : Val} (id : Nat)
    (answer : readVar env test s = .ok raw s) (truth : toBoolean raw w.hostObject = .ok chosen)
    (read : readVar env binding s = .ok v s) (address : env.vars.lookup target = some result)
    (fresh : s.cellAt result = some ⟨none, false⟩) (empty : s.jobs = #[]) (clean : s.microtaskErrors = #[]) :
    let out := if chosen then v else .bool false
    let final := {s.assign result out with region := 0}
    (Machine.runUnits (n+8) [(id, lastRead test binding target, env)] >>=
      fun _ => Machine.drainJobs (n+8) (n+8)) s = .ok () final ∧
      final.cellAt result = some ⟨some out, false⟩ := by
  dsimp only
  constructor
  · let final := {s.assign result (if chosen then v else .bool false) with region := 0}
    rw [M.bind_apply, lastUnit id answer truth read address]
    exact (Machine.drainJobs_of_empty (s := final) empty).trans (Machine.finishCheckpoint_ok_iff.mpr ⟨clean, rfl⟩)
  · change (s.assign result _).cellAt result = _
    rw [State.cellAt_assign_self, fresh]
    rfl

/-- A single prefix supplies both operands, including the cell changed
by reentry. Run only the remaining read and drain on that exact state. -/
structure Observation (w : World) (d : Display) (n : Nat) (p : Program)
    (result : Addr) (chosen : Bool) (v : Val) where
  link : CheckedLink p w d
  pre : List LinkedUnit
  id : Nat
  env : Env
  test : Name
  binding : Name
  target : Name
  atRead : State w
  raw : Val
  final : State w
  units : unitsOf link.linked = pre ++ [(id, lastRead test binding target, env)]
  ran : Machine.runUnits (n+8) pre link.ready = .ok () atRead
  answer : readVar env test atRead = .ok raw atRead
  truth : toBoolean raw w.hostObject = .ok chosen
  value : readVar env binding atRead = .ok v atRead
  address : env.vars.lookup target = some result
  fresh : atRead.cellAt result = some ⟨none, false⟩
  completed : (Machine.runUnits (n+8) [(id, lastRead test binding target, env)] >>=
    fun _ => Machine.drainJobs (n+8) (n+8)) atRead = .ok () final
  cell : final.cellAt result = some ⟨some (if chosen then v else .bool false), false⟩

/-- Prefix evidence common to both clean and failed checkpoints. -/
structure Reached (w : World) (d : Display) (n : Nat) (p : Program)
    (result : Addr) (chosen : Bool) (v : Val) where
  link : CheckedLink p w d
  pre : List LinkedUnit
  id : Nat
  env : Env
  test : Name
  binding : Name
  target : Name
  s : State w
  raw : Val
  units : unitsOf link.linked = pre ++ [(id, lastRead test binding target, env)]
  ran : Machine.runUnits (n+8) pre link.ready = .ok () s
  answer : readVar env test s = .ok raw s
  truth : toBoolean raw w.hostObject = .ok chosen
  value : readVar env binding s = .ok v s
  address : env.vars.lookup target = some result
  fresh : s.cellAt result = some ⟨none, false⟩

namespace Reached

variable (hit : Reached w d n p result chosen v)

def written : State w := {hit.s.assign result (if chosen then v else .bool false) with region := 0}

theorem before : beforeJobs w d (n+8) p = .ok () hit.written := by
  simp only [beforeJobs, M.bind_apply, hit.link.equation, hit.units, MachineExchange.append, hit.ran]
  exact lastUnit hit.id hit.answer hit.truth hit.value hit.address

theorem cell : hit.written.cellAt result = some ⟨some (if chosen then v else .bool false), false⟩ := by
  change (hit.s.assign result _).cellAt result = _
  rw [State.cellAt_assign_self, hit.fresh]
  rfl

def clean (empty : hit.s.jobs = #[]) (ok : hit.s.microtaskErrors = #[]) : Observation w d n p result chosen v :=
  let done := finishClean (n := n) hit.id hit.answer hit.truth hit.value hit.address hit.fresh empty ok
  ⟨hit.link, hit.pre, hit.id, hit.env, hit.test, hit.binding, hit.target, hit.s, hit.raw, hit.written,
    hit.units, hit.ran, hit.answer, hit.truth, hit.value, hit.address, hit.fresh, done.1, done.2⟩

/-- A last queued job has run from the state containing the conditional write.
The host reports its accumulated errors after dispatch, preserving the stopped state. -/
theorem reported {job : Job} {r : Machine.ReactionResult w} {stopped : State w}
    (step : Machine.stepJob (n+8) hit.written = .ok (some (job, r)) stopped)
    (empty : stopped.jobs = #[]) (dirty : stopped.microtaskErrors ≠ #[]) :
    Machine.runProgram w d (n+8) p = .unknown "uncaught exception in queueMicrotask callback" stopped := by
  rw [MachineCheckpoint.finish, hit.before]
  change Machine.drainJobs (n+8) (n+7+1) hit.written = _
  rw [Machine.drainJobs_of_stepJob step, Machine.drainJobs_of_empty empty]
  simp [Machine.finishCheckpoint, Array.isEmpty_iff, dirty, unknown]

end Reached

theorem Observation.program (o : Observation w d n p result chosen v) :
    Machine.runProgram w d (n+8) p = .ok () o.final := by
  rw [MachineCheckpoint.finish]
  simp only [beforeJobs, M.bind_apply, o.link.equation, o.units, MachineExchange.append, o.ran]
  exact o.completed

def observed (result : Addr) : Res w Unit → Option Val
  | .ok () t => (t.cellAt result).bind (·.value)
  | _ => none

theorem Observation.observed_eq (o : Observation w d n p result chosen v) :
    observed result (Machine.runProgram w d (n+8) p) = some (if chosen then v else .bool false) := by
  rw [o.program, observed, o.cell]
  rfl

theorem same_iff_masked (left : Observation w d n p result chosen v)
    (right : Observation w d n q result chosen v') (different : v ≠ v') :
    observed result (Machine.runProgram w d (n+8) p) =
      observed result (Machine.runProgram w d (n+8) q) ↔ chosen = false := by
  rw [left.observed_eq, right.observed_eq]
  cases chosen <;> simp [different]

/-- The machine comparison requires compatible active scopes. The recursive
evaluator's independent, scope-unrestricted refusal at its n+3 budget
remains in Operations.MissedReply. -/
theorem refuses (left : Observation w d n p result true v)
    (right : Observation w d n q result true v') (different : v ≠ v')
    (ok : OrderedMachine.compatible (OrderedMachine.active left.link) (OrderedMachine.active right.link) = true) :
    ¬ OrderedLinks p q ∧ (checkMoveSchedule [] p q).isOk = false := by
  have impossible : ¬ OrderedLinks p q := fun links =>
    Bool.noConfusion ((same_iff_masked left right different).mp
      (congrArg (observed result) (OrderedMachine.ordered links left.link right.link ok n)))
  exact ⟨impossible, Bool.eq_false_iff.mpr fun accepted =>
    impossible (checkMoveSchedule_ordered [] p q accepted)⟩

end EsmSplit.Approaches.Operations.MachineMissedReply

end
