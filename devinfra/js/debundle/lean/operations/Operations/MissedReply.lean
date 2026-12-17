module

public import Operations.Schedule
public import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.OrderedRunComparison

@[expose] public section

namespace EsmSplit.Approaches.Operations.MissedReply

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

/-- The final read can come from a moved live binding or a stale import. -/
def lastRead (reply binding target : Name) : CoreJS.Stmt :=
  .decl .const target (.cond (.var reply) (.var binding) (.bool false))

variable {w : World} {p q : Program} {display : Display} {n : Nat} {result : Addr}
  {chosen : Bool} {v v' : Val}

/-- The reply and binding values come from the actual prefix, which may
include calls back into JS. No completed whole-program run is assumed. -/
inductive Reached (w : World) (display : Display) (n : Nat) (p : Program)
    (result : Addr) (chosen : Bool) (v : Val) : Prop where
  | intro (linked : CheckedLink p w display) {pre : List LinkedUnit} {id : Nat} {env : Env}
      {reply binding target : Name} {s : State w} {answer : Val}
      (units : unitsOf linked.linked = pre ++ [(id, lastRead reply binding target, env)])
      (ran : runUnits (n + 3) pre linked.ready = .ok () s)
      (test : linkedValue s env reply = some answer)
      (truth : toBoolean answer w.hostObject = .ok chosen)
      (read : linkedValue s env binding = some v)
      (address : env.vars.lookup target = some result)
      (fresh : s.cellAt result = some ⟨none, false⟩) :
      Reached w display n p result chosen v

def observed (result : Addr) : Res w Unit → Option Val
  | .ok () t => (t.cellAt result).bind (·.value)
  | _ => none

theorem Reached.observed_eq (hit : Reached w display n p result chosen v) :
    observed result (runProgram w display (n + 3) p) = some (if chosen then v else .bool false) := by
  obtain @⟨linked, pre, id, env, reply, binding, target, s, answer, units, ran, test, truth,
    read, address, fresh⟩ := hit
  let start := { s with region := id + 1 }
  have cond := read_linked (s := start) (env := env) (x := reply) test
  have yes := read_linked (s := start) (env := env) (x := binding) read
  have step : evalExpr (n + 2) env (.cond (.var reply) (.var binding) (.bool false)) start =
      .ok (if chosen then v else .bool false) start := by
    have ret {α : Type} (x : α) (t : State w) : (pure x : M w α) t = .ok x t := rfl
    cases chosen <;> simp only [evalExpr, M.bind_apply, cond, truth, lift, ret, Bool.false_eq_true, ↓reduceIte, yes]
  rw [run_after_link _ linked, units, runUnits_append, M.bind_apply, ran]
  simp only [runUnits, runUnit, CoreJS.inRegion, modifyState, lastRead, execStmt, M.bind_apply]
  rw [step]
  simp only [initVar, address]
  change ((s.assign result (if chosen then v else .bool false)).cellAt result).bind (·.value) = _
  rw [State.cellAt_assign_self, fresh]
  rfl

/-- With different captured values the final cells agree exactly on
falsy replies. The values need not be Booleans or even primitives. -/
theorem same_iff_masked (left : Reached w display n p result chosen v)
    (right : Reached w display n q result chosen v') (different : v ≠ v') :
    observed result (runProgram w display (n + 3) p) =
      observed result (runProgram w display (n + 3) q) ↔ chosen = false := by
  rw [left.observed_eq, right.observed_eq]
  cases chosen <;> simp [different]

theorem refuses (left : Reached w display n p result true v)
    (right : Reached w display n q result true v') (different : v ≠ v') :
    ¬ OrderedLinks p q ∧ (checkMoveSchedule [] p q).isOk = false := by
  have impossible : ¬ OrderedLinks p q := fun links =>
    Bool.noConfusion ((same_iff_masked left right different).mp
      (congrArg (observed result) (links.equalRuns w display (n + 3))))
  exact ⟨impossible, Bool.eq_false_iff.mpr fun accepted =>
    impossible (checkMoveSchedule_ordered [] p q accepted)⟩

end EsmSplit.Approaches.Operations.MissedReply

end
