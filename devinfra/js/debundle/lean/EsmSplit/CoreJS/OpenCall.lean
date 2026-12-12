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

/-- One executable initializer `const x = f(arg)` after hoisting. -/
structure TerminalCall where
  id : Nat
  callee : Val
  argument : Val
  result : Addr

def TerminalCall.pending (site : TerminalCall) : OpenCall w :=
  ⟨site.callee, [site.argument], fun value => do
    setCell site.result value
    modifyState fun s => { s with region := 0 }⟩

def linkedValue (s : State w) (env : Env) (name : Name) : Option Val := do
  let cell ← env.vars.lookup name
  (← s.cellAt cell).value

/-- Check only syntax and linker data. In particular a missing or still
uninitialized operand cannot pass by raising the same error on both sides. -/
def terminalCall? (linked : CheckedLink source World.probe []) : Option TerminalCall :=
  if linked.ready.region = 0 then
    match captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert) with
    | [(id, .decl .const x (.call (.var f) [.var arg]), env)] =>
      match linkedValue linked.ready env f, linkedValue linked.ready env arg, env.vars.lookup x with
      | some callee, some value, some result =>
        if linked.ready.cellAt result = some ⟨none, false⟩ then some ⟨id, callee, value, result⟩ else none
      | _, _, _ => none
    | _ => none
  else none

private theorem pure_apply {α : Type} (v : α) (s : State w) :
    (pure v : M w α) s = .ok v s := rfl

private theorem read_linked {s : State w} {env : Env} {x : Name} {v : Val}
    (ready : linkedValue s env x = some v) : readVar env x s = .ok v s := by
  unfold linkedValue at ready
  cases found : env.vars.lookup x with
  | none => simp [found] at ready
  | some a =>
    cases cell : s.cellAt a with
    | none => simp [found, cell] at ready
    | some binding =>
      obtain ⟨value, mutable⟩ := binding
      simp [found, cell] at ready
      subst value
      simp [readVar, found, M.bind_apply, getState, cell, pure_apply]

/-- Two ticks evaluate the direct callee and singleton argument list.
Neither the dispatch nor an evaluation of the program is a premise. -/
theorem terminalCall_reaches {linked : CheckedLink source World.probe []} {site : TerminalCall}
    (checked : terminalCall? linked = some site) (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    Reaches source display dispatch (n + 2) site.id site.pending
      { linkState w display linked.ready with region := site.id + 1 } := by
  unfold terminalCall? at checked
  split at checked <;> try contradiction
  next root =>
    split at checked <;> try contradiction
    next id x f arg env cut =>
      split at checked <;> try contradiction
      next callee value result hf ha hx =>
        split at checked <;> try contradiction
        cases checked
        refine ⟨linked.forWorld w display, [], env, x, .var f, [.var arg], [], root, cut, ?_⟩
        let s := { linkState w display linked.ready with region := id + 1 }
        have fn := read_linked (s := s) (env := env) (x := f) (v := callee) hf
        have input := read_linked (s := s) (env := env) (x := arg) (v := value) ha
        simp only [s] at fn input
        simp only [suspend, run, List.foldr_nil, pure_bind, evalExpr, evalArgs, Expr.argument,
          Bool.false_eq_true, ↓reduceIte, initVar, hx, M.bind_apply, modifyState, CheckedLink.forWorld,
          TerminalCall.pending, pure_apply, fn, input]
        rfl

/-- Both complete schedules finish for every actual return or throw. The
handler may have reentered JS and changed the state before replying. -/
theorem OrderedLinks.terminalReplies (proof : OrderedLinks source candidate)
    {linked : CheckedLink source World.probe []} {site : TerminalCall}
    (checked : terminalCall? linked = some site) (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    let atCall := { linkState w display linked.ready with region := site.id + 1 }
    let reply := dispatch (n + 2) site.callee .undef [site.argument] atCall
    let full := fun p => ((link p >>= fun ms => run dispatch (n + 4) (unitsOf ms))
      (initialState w p.regions display))
    let both := fun outcome => full source = outcome ∧ full candidate = outcome
    (∀ v next, reply = .ok v next → ∃ final, site.pending.resume v next = .ok () final ∧
      both (.ok () final)) ∧
    (∀ e next, reply = .throw e next → both (.throw e next)) := by
  have hit := terminalCall_reaches checked display dispatch n
  dsimp only
  rw [hit.run, (proof.openCall hit).run]
  constructor
  · intro v next h
    simp only [OpenCall.invoke, M.bind_apply, TerminalCall.pending, h]
    exact ⟨_, rfl, rfl, rfl⟩
  · intro e next h
    simp [OpenCall.invoke, M.bind_apply, TerminalCall.pending, h]

end CoreJS.HoistedFunctionLink

end
