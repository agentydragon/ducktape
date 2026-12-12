module

public import EsmSplit.CoreJS.OpenCall

@[expose] public section

namespace CoreJS.HoistedFunctionLink

open LinkedBehavior DirectCallSchedule

variable {w : World} {source candidate : Program} {display : Display}

/-- A statement call has no binding to initialize on return. -/
structure ExpressionCall where
  id : Nat
  callee : Val
  args : List Val
  rest : List LinkedUnit

def ExpressionCall.pending (site : ExpressionCall) (dispatch : Nat → Call w) (n : Nat) : OpenCall w :=
  ⟨site.callee, site.args, fun _ => do
    modifyState fun s => { s with region := 0 }
    run dispatch (n + 2) site.rest⟩

def suspendExpression (dispatch : Nat → Call w) (n : Nat) (pre : List LinkedUnit)
    (id : Nat) (env : Env) (f : Expr) (args : List Expr) (rest : List LinkedUnit) :
    M w ExpressionCall := do
  run dispatch (n + 2) pre
  modifyState fun s => { s with region := id + 1 }
  return ⟨id, ← evalExpr n env f, ← evalArgs n env args, rest⟩

private theorem suspendExpression_invoke (dispatch : Nat → Call w) (n : Nat) (pre : List LinkedUnit)
    (id : Nat) (env : Env) (f : Expr) (args : List Expr) (rest : List LinkedUnit) :
    run dispatch (n + 2) (pre ++ (id, .expr (.call f args), env) :: rest) =
      (suspendExpression dispatch n pre id env f args rest >>= fun c =>
        (c.pending dispatch n).invoke (dispatch n)) := by
  rw [run_append, run_cons]
  simp only [step, LinkedUnit.id, LinkedUnit.env, inRegion, directExprCall,
    suspendExpression, ExpressionCall.pending, OpenCall.invoke, bind_assoc, pure_bind]

/-- Select by position among executable units, never by a detached statement
or environment. A stopped prefix, callee or argument cannot produce a cut. -/
def expressionCut? (linked : CheckedLink source w display) (dispatch : Nat → Call w) (n k : Nat) :
    Option (ExpressionCall × State w) :=
  let units := captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert)
  if linked.ready.region = 0 then
    match units.drop k with
    | (id, .expr (.call f args), env) :: rest =>
      match suspendExpression dispatch n (units.take k) id env f args rest linked.ready with
      | .ok site s => some (site, s)
      | _ => none
    | _ => none
  else none

variable {dispatch : Nat → Call w} {n k : Nat} {site : ExpressionCall} {s : State w}

def ReachesExpression (p : Program) (display : Display) (dispatch : Nat → Call w) (n k : Nat)
    (site : ExpressionCall) (s : State w) : Prop :=
  ∃ linked : CheckedLink p w display, expressionCut? linked dispatch n k = some (site, s)

theorem ReachesExpression.run (hit : ReachesExpression source display dispatch n k site s) :
    ((link source >>= fun ms => DirectCallSchedule.run dispatch (n + 2) (unitsOf ms))
      (initialState w source.regions display)) = (site.pending dispatch n).invoke (dispatch n) s := by
  obtain ⟨linked, checked⟩ := hit
  simp only [M.bind_apply, linked.equation]
  unfold expressionCut? at checked
  dsimp only at checked
  split at checked <;> try contradiction
  next root =>
    split at checked <;> try contradiction
    next id f args env rest cut =>
      split at checked <;> try contradiction
      next _ _ reached =>
        cases checked
        rw [directCalls_filter_inert dispatch (n + 1) _ _ root,
          ← DirectCallSchedule.run_same dispatch _ (captured _),
          ← List.take_append_drop k (captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert)), cut,
          suspendExpression_invoke, M.bind_apply, reached]

theorem ReachesExpression.runProgram (hit : ReachesExpression source display callFn n k site s) :
    CoreJS.runProgram w display (n + 2) source = (site.pending callFn n).invoke (callFn n) s := by
  simpa only [CoreJS.runProgram, run_callFn] using hit.run

/-- Transfer the actual cut, including the captured suffix and every effect
of evaluating the prefix and arguments, before the handler answers. -/
theorem OrderedLinks.expressionCall (proof : OrderedLinks source candidate)
    (hit : ReachesExpression source display dispatch n k site s) :
    ReachesExpression candidate display dispatch n k site s := by
  obtain ⟨pair, ready, _, _, same, _⟩ := proof
  obtain ⟨linked, checked⟩ := hit
  have eq := linked.equation.symm.trans (link_from_probe pair.before w display)
  simp only [Res.ok.injEq] at eq
  refine ⟨pair.after.forWorld w display, ?_⟩
  unfold expressionCut? at checked ⊢
  rw [eq.1, OrderedRegion.sameUnits_capture same, eq.2, ready] at checked
  exact checked

theorem OrderedLinks.expressionReplies (proof : OrderedLinks source candidate)
    (hit : ReachesExpression source display dispatch n k site s) :
    let reply := dispatch n site.callee .undef site.args s
    let full := fun p => ((link p >>= fun ms => run dispatch (n + 2) (unitsOf ms))
      (initialState w p.regions display))
    let both := fun outcome => full source = outcome ∧ full candidate = outcome
    (∀ v next, reply = .ok v next → both (run dispatch (n + 2) site.rest { next with region := 0 })) ∧
    (∀ e next, reply = .throw e next → both (.throw e next)) := by
  dsimp only
  rw [hit.run, (proof.expressionCall hit).run]
  constructor <;> intro _ _ h <;>
    simp [OpenCall.invoke, ExpressionCall.pending, M.bind_apply, h, modifyState]

end CoreJS.HoistedFunctionLink

end
