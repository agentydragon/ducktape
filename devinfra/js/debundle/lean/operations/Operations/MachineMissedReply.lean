module

public import Operations.Schedule
public import Operations.OrderedExecution
public import Operations.MachineSegments

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineMissedReply

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {d : Display} {n : Nat} {result : Addr}
  {chosen : Bool} {v v' : Val}

def lastRead (reply binding target : Name) : CoreJS.Stmt :=
  .decl .const target (.cond (.var reply) (.var binding) (.bool false))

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
