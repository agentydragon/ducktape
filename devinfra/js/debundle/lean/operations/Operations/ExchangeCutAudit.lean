module

public import Operations.GraphExchangeRetainedReply
public import Operations.PrefixOutcomes

@[expose] public section

/-! Compatibility proofs for the recursive evaluator. Machine cursors
obtain their own evidence on each link and do not use these transfers. -/

namespace EsmSplit.Approaches.Operations.ExchangeCut

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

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

private theorem same : ∀ units : List LinkedUnit, SameUnits units units
  | [] => .nil
  | (_, stmt, env) :: rest => .cons ⟨rfl, rfl, Agree.refl stmt.free env⟩ (same rest)

/-- Transfer every finite retained conversation for the installed program
from the source cut alone. A propagated host failure ends at the reply
state; only a return resumes the suffix containing confirmation. -/
theorem Checked.replies {state : GraphState} {actual : Except String Program}
    (proof : Checked state.installed state.layout.installed)
    {output : Program}
    (readback : state.CertifiedOutput actual output)
    {w : World} {n : Nat} {site : TerminalCall} {rest : List LinkedUnit}
    {s : State w} {host : String} {a : Addr} {o : Obj}
    (outside : site.id ∉ proof.left.map LinkedUnit.id)
    (hit : Reaches state.installed state.startupDisplay callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host host) (arg : site.argument = .obj a)
    (route : hostFallback s host a) (allocated : s.objAt a = some o) :
    RetainedReplyTransfer (source := state.installed) (candidate := output)
      state.startupDisplay n site rest s host a o := by
  rw [readback.target]
  exact matchedReaches_retainedReplies hit (proof.reaches outside hit) (same rest)
    callee arg route allocated

end EsmSplit.Approaches.Operations.ExchangeCut

namespace EsmSplit.Approaches.Operations.PrefixOutcomes

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {n : Nat}

theorem reaches_iff (cut : ExchangeCut.Checked p q) {id : Nat} {c : OpenCall w} {s : State w}
    (left : id ∉ cut.left.map LinkedUnit.id) (right : id ∉ cut.right.map LinkedUnit.id) :
    Reaches p d callFn n id c s ↔ Reaches q d callFn n id c s :=
  ⟨cut.reaches left, (reverse cut).reaches right⟩

end EsmSplit.Approaches.Operations.PrefixOutcomes

end
