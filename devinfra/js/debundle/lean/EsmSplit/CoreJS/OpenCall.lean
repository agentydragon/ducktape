module

public import EsmSplit.CoreJS.HoistedFunctionLink

@[expose] public section

namespace CoreJS.HoistedFunctionLink

open LinkedBehavior DirectCallSchedule

variable {w : World} {source candidate : Program} {display : Display}

/-- A direct initializer has evaluated the callee and arguments, but has not
called it. The receiver of a direct expression call is always undefined. -/
structure OpenCall (w : World) where
  callee : Val
  args : List Val
  resume : Val → M w Unit

/-- Only a normal reply initializes the binding and runs the suffix. Both
paths keep the effects of the handler, including any calls back into JS. -/
def OpenCall.invoke (c : OpenCall w) (handler : Call w) : M w Unit :=
  handler c.callee .undef c.args >>= c.resume

/-- Cut just before the outer call in a direct const initializer. Earlier
units and later units use the same dispatch as the complete schedule. -/
def suspend (dispatch : Nat → Call w) (n : Nat) (pre : List LinkedUnit) (id : Nat)
    (env : Env) (x : Name) (f : Expr) (args : List Expr) (rest : List LinkedUnit) : M w (OpenCall w) := do
  run dispatch (n + 2) pre
  modifyState fun s => { s with region := id + 1 }
  let callee ← evalExpr n env f
  let values ← evalArgs n env args
  return ⟨callee, values, fun v => do
    initVar env x v
    modifyState fun s => { s with region := 0 }
    run dispatch (n + 2) rest⟩

private theorem run_append (dispatch : Nat → Call w) (fuel : Nat) (pre rest : List LinkedUnit) :
    run dispatch fuel (pre ++ rest) =
      (run dispatch fuel pre >>= fun _ => run dispatch fuel rest) := by
  induction pre with
  | nil => rfl
  | cons u us ih => simp only [List.cons_append, run_cons, ih, bind_assoc]

theorem suspend_invoke (dispatch : Nat → Call w) (n : Nat) (pre : List LinkedUnit) (id : Nat)
    (env : Env) (x : Name) (f : Expr) (args : List Expr) (rest : List LinkedUnit) :
    run dispatch (n + 2) (pre ++ (id, .decl .const x (.call f args), env) :: rest) =
      (suspend dispatch n pre id env x f args rest >>= fun c => c.invoke (dispatch n)) := by
  rw [run_append, run_cons]
  simp only [step, LinkedUnit.id, LinkedUnit.env, inRegion, directExprCall,
    suspend, OpenCall.invoke, bind_assoc, pure_bind]

private theorem captured (us : List LinkedUnit) : SameUnits (captureUnits us) us := by
  induction us with
  | nil => exact .nil
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    refine .cons ⟨rfl, rfl, rfl, rfl, fun x hx => ?_⟩ ih
    show (stmt.free.eraseDups.filterMap fun y => (env.vars.lookup y).map (y, ·)).lookup x = _
    simp only [lookup_filterMap, List.mem_eraseDups, hx, ite_true]

/-- Select a call on the actual executable schedule. A stopped prefix,
callee or argument evaluation cannot witness this relation. -/
def Reaches (p : Program) (display : Display) (dispatch : Nat → Call w) (n id : Nat)
    (c : OpenCall w) (atCall : State w) : Prop :=
  ∃ linked : CheckedLink p w display, ∃ pre env x f args rest,
    linked.ready.region = 0 ∧
    captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert) =
      pre ++ (id, .decl .const x (.call f args), env) :: rest ∧
    suspend dispatch n pre id env x f args rest linked.ready = .ok c atCall

/-- Plugging in dispatch recovers the unfiltered linked run. -/
theorem Reaches.run {p : Program} {dispatch : Nat → Call w} {n id : Nat} {c : OpenCall w} {s : State w}
    (hit : Reaches p display dispatch n id c s) :
    ((link p >>= fun linked => DirectCallSchedule.run dispatch (n + 2) (unitsOf linked))
      (initialState w p.regions display)) = c.invoke (dispatch n) s := by
  obtain ⟨linked, pre, env, x, f, args, rest, root, cut, reached⟩ := hit
  simp only [M.bind_apply, linked.equation]
  rw [directCalls_filter_inert dispatch (n + 1) _ _ root, ← DirectCallSchedule.run_same dispatch _ (captured _),
    cut, suspend_invoke, M.bind_apply, reached]

/-- The production evaluator factors at the same boundary, even if the
ordinary handler cannot answer the call. -/
theorem Reaches.runProgram {p : Program} {n id : Nat} {c : OpenCall w} {s : State w}
    (hit : Reaches p display callFn n id c s) :
    CoreJS.runProgram w display (n + 2) p = c.invoke (callFn n) s := by
  simpa only [CoreJS.runProgram, run_callFn] using hit.run

/-- The same call is reached with the same complete state and continuation,
including its behavior on every reply. No completion of the handler or the
suffix is required. -/
theorem OrderedLinks.openCall (proof : OrderedLinks source candidate)
    {dispatch : Nat → Call w} {n id : Nat} {c : OpenCall w} {s : State w}
    (hit : Reaches source display dispatch n id c s) : Reaches candidate display dispatch n id c s := by
  obtain ⟨pair, ready, _, _, same, _⟩ := proof
  obtain ⟨linked, pre, env, x, f, args, rest, root, cut, reached⟩ := hit
  have eq := linked.equation.symm.trans (link_from_probe pair.before w display)
  simp only [Res.ok.injEq] at eq
  rw [eq.1, OrderedRegion.sameUnits_capture same] at cut
  rw [eq.2, ready] at root reached
  exact ⟨pair.after.forWorld w display, pre, env, x, f, args, rest, root, cut, reached⟩

end CoreJS.HoistedFunctionLink

end
