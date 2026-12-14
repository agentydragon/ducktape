module

public import Operations.GraphExchangeRetainedReply
public import Operations.GraphTrace
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.ExchangeCut

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

/-- A checked exchange followed by one shared captured schedule. The
unchanged part may run arbitrary effects before the call of interest. -/
structure Checked (p q : Program) where
  pair : CheckedProbePair p q
  ready : pair.before.ready = pair.after.ready
  left : List LinkedUnit
  right : List LinkedUnit
  tail : List LinkedUnit
  source : executableUnits pair.before = left ++ tail
  target : executableUnits pair.after = right ++ tail
  runs : ExactProjectedSwap.EqualRuns pair.before.ready left right

private theorem splitAtCall {left tail pre rest : List LinkedUnit} {u : LinkedUnit}
    (outside : u.id ∉ left.map LinkedUnit.id)
    (cut : left ++ tail = pre ++ u :: rest) :
    ∃ middle, pre = left ++ middle ∧ tail = middle ++ u :: rest := by
  induction left generalizing pre with
  | nil => exact ⟨pre, rfl, cut⟩
  | cons x xs ih =>
    cases pre with
    | nil =>
      have h : x = u := (List.cons.inj cut).1
      exact False.elim (outside (by simp [h]))
    | cons y ys =>
      obtain ⟨rfl, cut'⟩ := List.cons.inj cut
      obtain ⟨mid, rfl, eq⟩ := ih (fun h => outside (List.mem_cons_of_mem _ h)) cut'
      exact ⟨mid, rfl, eq⟩

/-- One source witness suffices. No target run or particular reply is
assumed. The suspension must succeed, so a stop cannot supply the hit. -/
theorem Checked.reaches {p q : Program} (proof : Checked p q)
    {w : World} {display : Display} {n id : Nat} {c : OpenCall w} {s : State w}
    (outside : id ∉ proof.left.map LinkedUnit.id)
    (hit : Reaches p display callFn n id c s) : Reaches q display callFn n id c s := by
  obtain ⟨linked, pre, env, x, f, args, rest, root, cut, reached⟩ := hit
  have eq := linked.equation.symm.trans (link_from_probe proof.pair.before w display)
  simp only [Res.ok.injEq] at eq
  rw [eq.1] at cut
  change executableUnits proof.pair.before = _ at cut
  rw [proof.source] at cut
  obtain ⟨mid, rfl, tail⟩ := splitAtCall outside cut
  rw [eq.2] at root reached
  refine ⟨proof.pair.after.forWorld w display, proof.right ++ mid, env, x, f, args, rest, ?_, ?_, ?_⟩
  · rw [proof.ready] at root
    exact root
  · change executableUnits proof.pair.after = _
    rw [proof.target, tail, List.append_assoc]
  · change suspend callFn n (proof.right ++ mid) id env x f args rest
      (linkState w display proof.pair.after.ready) = _
    rw [← proof.ready]
    simp only [suspend, run_append, DirectCallSchedule.run_callFn, M.bind_apply] at reached ⊢
    rw [← proof.runs w display (n + 2)]
    exact reached

/-- Check against actual executable units. Only the first count units
are permuted. The rest must agree on syntax, IDs and lexical captures. -/
def check {p q : Program} (pair : CheckedProbePair p q) (count : Nat) : Except String (Checked p q) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "different link states"
  let us := (unitsOf pair.before.linked).filter fun u => !u.stmt.inert
  let vs := (unitsOf pair.after.linked).filter fun u => !u.stmt.inert
  let some ⟨same⟩ := sameUnits? (us.drop count) (vs.drop count)
    | throw "changed tail"
  let (steps, ⟨runs⟩) ← (ExactProjectedSwap.checkScheduleSteps pair.before.ready
    (captureUnits (us.take count)) (captureUnits (vs.take count))).mapError (·.reason)
  unless steps > 0 do throw "expected an exchange"
  have split (xs : List LinkedUnit) :
      captureUnits xs = captureUnits (xs.take count) ++ captureUnits (xs.drop count) := by
    rw [captureUnits, captureUnits, captureUnits, ← List.map_append, List.take_append_drop]
  return ⟨pair, ready, captureUnits (us.take count), captureUnits (vs.take count), captureUnits (us.drop count),
    by unfold executableUnits; exact split us,
    by unfold executableUnits; rw [OrderedRegion.sameUnits_capture same]; exact split vs, runs⟩

private theorem same : ∀ units : List LinkedUnit, SameUnits units units
  | [] => .nil
  | (_, stmt, env) :: rest => .cons ⟨rfl, rfl, Agree.refl stmt.free env⟩ (same rest)

/-- Transfer every finite retained conversation for the installed program
from the source cut alone. A propagated host failure ends at the reply
state; only a return resumes the suffix containing confirmation. -/
theorem Checked.replies {state : GraphState} {actual : Except String Program}
    (proof : Checked state.installed state.layout.installed)
    (readback : state.Readback false actual)
    {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    {w : World} {n : Nat} {site : TerminalCall} {rest : List LinkedUnit}
    {s : State w} {host : String} {a : Addr} {o : Obj}
    (outside : site.id ∉ proof.left.map LinkedUnit.id)
    (hit : Reaches state.installed state.startupDisplay callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host host) (arg : site.argument = .obj a)
    (route : hostFallback s host a) (allocated : s.objAt a = some o) :
    RetainedReplyTransfer (source := state.installed) (candidate := output)
      state.startupDisplay n site rest s host a o := by
  rw [Except.ok.inj (installed.symm.trans readback.installed)]
  exact matchedReaches_retainedReplies hit (proof.reaches outside hit) (same rest)
    callee arg route allocated

end EsmSplit.Approaches.Operations.ExchangeCut

end
