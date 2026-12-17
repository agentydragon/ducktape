module

public import EsmSplit.CoreJS.DirectCallSchedule
public import EsmSplit.CoreJS.HoistedFunctionLink
public import EsmSplit.CoreJS.LinkedRun

@[expose] public section

namespace CoreJS.HoistedFunctionLink

open LinkedBehavior DirectCallSchedule

variable {w : World} {source candidate : Program} {display : Display}

/-- Inert declarations disappear after linking even with open call dispatch.
Every successful top-level step resets the allocation region, including a
call whose handler changed the region before returning. -/
theorem directCalls_filter_inert (dispatch : Nat → Call w) (fuel : Nat) (units : List LinkedUnit)
    (s : State w) (root : s.region = 0) :
    DirectCallSchedule.run dispatch (fuel + 1) units s =
      DirectCallSchedule.run dispatch (fuel + 1) (units.filter fun u => !u.stmt.inert) s := by
  refine ScheduleLaws.filterIdle (DirectCallSchedule.run dispatch (fuel+1))
    (fun u => DirectCallSchedule.step dispatch (fuel+1) u.id u.stmt u.env)
    (DirectCallSchedule.run_cons dispatch (fuel+1)) (fun u => u.stmt.inert) ?_ ?_ units s root
  · intro u idle t root
    have step : DirectCallSchedule.step dispatch (fuel+1) u.id u.stmt u.env = unitStep (fuel+1) u := by
      unfold DirectCallSchedule.step
      split
      next => simp_all [Stmt.inert]
      next => simp_all [Stmt.inert]
      next => rfl
    rw [step, unitStep, runUnit_inert_succ idle]
    cases t
    simp_all
  · intro u t flow next _ ran
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ran
    rfl

/-- Lift an execution comparison of the active units to the two full linked
programs. The emptiness check on the original schedules accounts for zero fuel. -/
theorem directCalls_of_active {source candidate : Program} (pair : CheckedProbePair source candidate)
    (ready : pair.before.ready = pair.after.ready) (root : pair.before.ready.region = 0)
    (empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty)
    (w : World) (display : Display) (dispatch : Nat → Call w) (fuel : Nat)
    (active : ∀ n, DirectCallSchedule.run dispatch (n + 1)
        ((unitsOf pair.before.linked).filter fun u => !u.stmt.inert) (linkState w display pair.before.ready) =
      DirectCallSchedule.run dispatch (n + 1)
        ((unitsOf pair.after.linked).filter fun u => !u.stmt.inert) (linkState w display pair.before.ready)) :
    ((link source >>= fun linked => DirectCallSchedule.run dispatch fuel (unitsOf linked))
      (initialState w source.regions display)) =
    ((link candidate >>= fun linked => DirectCallSchedule.run dispatch fuel (unitsOf linked))
      (initialState w candidate.regions display)) := by
  refine pair.run_of_active ready root empty w display (DirectCallSchedule.run dispatch) ?_
    (directCalls_filter_inert dispatch) fuel active
  intro units s
  cases units <;> rfl

/-- Open dispatch on direct initializer and expression calls in the original,
unfiltered linked programs, including abrupt returns and reentrant calls. -/
theorem OrderedLinks.directCalls {source candidate : Program} (proof : OrderedLinks source candidate)
    (w : World) (display : Display) (dispatch : Nat → Call w) (fuel : Nat) :
    ((link source >>= fun linked => DirectCallSchedule.run dispatch fuel (unitsOf linked))
      (initialState w source.regions display)) =
    ((link candidate >>= fun linked => DirectCallSchedule.run dispatch fuel (unitsOf linked))
      (initialState w candidate.regions display)) := by
  obtain ⟨pair, ready, root, empty, same, _⟩ := proof
  exact directCalls_of_active pair ready root empty w display dispatch fuel fun n =>
    congrFun (DirectCallSchedule.run_same dispatch (n + 1) same) _

/-- A direct call has evaluated the callee and arguments, but has not
called it. The receiver of a direct expression call is always undefined. -/
structure OpenCall (w : World) where
  callee : Val
  args : List Val
  resume : Val → M w Unit

/-- Only a normal reply runs the continuation. Both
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

theorem run_append (dispatch : Nat → Call w) (fuel : Nat) (pre rest : List LinkedUnit) :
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

theorem captured (us : List LinkedUnit) : SameUnits (captureUnits us) us := by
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

/-- One direct initializer `const x = f(arg)`, without its suffix. -/
structure TerminalCall where
  id : Nat
  callee : Val
  argument : Val
  result : Addr

def TerminalCall.pending (site : TerminalCall) : OpenCall w :=
  ⟨site.callee, [site.argument], fun value => do
    setCell site.result value
    modifyState fun s => { s with region := 0 }⟩

def TerminalCall.withRest (site : TerminalCall) (dispatch : Nat → Call w) (n : Nat)
    (rest : List LinkedUnit) : OpenCall w :=
  ⟨site.callee, [site.argument], fun v => do
    site.pending.resume v
    run dispatch (n + 4) rest⟩

def linkedValue (s : State w) (env : Env) (name : Name) : Option Val := do
  let cell ← env.vars.lookup name
  (← s.cellAt cell).value

/-- Resolve both operands in the current state, including writes by earlier calls. -/
def directInitializer? (s : State w) (u : LinkedUnit) : Option TerminalCall :=
  match u with
  | (id, .decl .const x (.call (.var f) [.var arg]), env) =>
    match linkedValue s env f, linkedValue s env arg, env.vars.lookup x with
    | some callee, some value, some result =>
      if s.cellAt result = some ⟨none, false⟩ then some ⟨id, callee, value, result⟩ else none
    | _, _, _ => none
  | _ => none

/-- Check only syntax and linker data. In particular a missing or still
uninitialized operand cannot pass by raising the same error on both sides. -/
def terminalCall? (linked : CheckedLink source World.probe []) : Option TerminalCall :=
  if linked.ready.region = 0 then
    match executableUnits linked with
    | [u] => directInitializer? linked.ready u
    | _ => none
  else none

private theorem pure_apply {α : Type} (v : α) (s : State w) :
    (pure v : M w α) s = .ok v s := rfl

theorem read_linked {s : State w} {env : Env} {x : Name} {v : Val}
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

variable {dispatch : Nat → Call w} {n : Nat} {u : LinkedUnit} {rest : List LinkedUnit}
  {s : State w} {site : TerminalCall}

/-- A cursor on the actual captured schedule. A call advances only on a
successful reply; ordinary units advance only after their actual evaluator
step completes. The untouched suffix is never evaluated by the relation. -/
inductive AfterPrefix (p : Program) (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    List LinkedUnit → State w → Prop where
  | start (linked : CheckedLink p w display) (root : linked.ready.region = 0) :
      AfterPrefix p display dispatch n (executableUnits linked) linked.ready
  | runUnit {u rest s next}
      (before : AfterPrefix p display dispatch n (u :: rest) s)
      (ran : DirectCallSchedule.run dispatch (n + 4) [u] s = .ok () next) :
      AfterPrefix p display dispatch n rest next
  | resume {u rest s site next}
      (before : AfterPrefix p display dispatch n (u :: rest) s)
      (checked : directInitializer? s u = some site)
      (reply : site.pending.invoke (dispatch (n + 2)) { s with region := site.id + 1 } = .ok () next) :
      AfterPrefix p display dispatch n rest next

private theorem withRest_nil (site : TerminalCall) (dispatch : Nat → Call w) (n : Nat) :
    site.withRest dispatch n [] = site.pending := by
  simp [TerminalCall.withRest, run, TerminalCall.pending]

theorem suspend_checked {pre : List LinkedUnit} {initial : State w}
    (ran : run dispatch (n + 4) pre initial = .ok () s)
    (checked : directInitializer? s u = some site) (tail : List LinkedUnit) :
    ∃ env x f arg, u = (site.id, .decl .const x (.call (.var f) [.var arg]), env) ∧
      suspend dispatch (n + 2) pre site.id env x (.var f) [.var arg] tail initial =
        .ok (site.withRest dispatch n tail) { s with region := site.id + 1 } := by
  unfold directInitializer? at checked
  split at checked <;> try contradiction
  next id x f arg env =>
    split at checked <;> try contradiction
    next callee value result hf ha hx =>
      split at checked <;> try contradiction
      cases checked
      refine ⟨env, x, f, arg, rfl, ?_⟩
      have fn := read_linked (s := { s with region := id + 1 }) (env := env) (x := f) (v := callee) hf
      have input := read_linked (s := { s with region := id + 1 }) (env := env) (x := arg) (v := value) ha
      simp only [suspend, M.bind_apply, ran, modifyState, evalExpr, evalArgs, Expr.argument,
        Bool.false_eq_true, ↓reduceIte, initVar, hx, pure_apply, fn, input]
      simp only [TerminalCall.withRest, TerminalCall.pending, bind_assoc, List.append_nil]

private theorem AfterPrefix.cut (before : AfterPrefix source display dispatch n rest s) :
    ∃ linked : CheckedLink source w display, ∃ pre,
      linked.ready.region = 0 ∧ executableUnits linked = pre ++ rest ∧
      run dispatch (n + 4) pre linked.ready = .ok () s := by
  induction before with
  | start linked root => exact ⟨linked, [], root, rfl, rfl⟩
  | @runUnit u rest s next _ ran ih =>
    obtain ⟨linked, pre, root, cut, prefixRun⟩ := ih
    refine ⟨linked, pre ++ [u], root, ?_, ?_⟩
    · rw [cut]
      simp [List.append_assoc]
    rw [run_append]
    simp only [M.bind_apply, prefixRun, ran]
  | @resume u rest s site next _ checked reply ih =>
    obtain ⟨linked, pre, root, cut, ran⟩ := ih
    obtain ⟨env, x, f, arg, rfl, hit⟩ := suspend_checked ran checked []
    refine ⟨linked, pre ++ [(site.id, .decl .const x (.call (.var f) [.var arg]), env)], root, ?_, ?_⟩
    · simp [cut]
    rw [withRest_nil] at hit
    rw [suspend_invoke dispatch (n + 2) pre site.id env x (.var f) [.var arg] [], M.bind_apply, hit]
    exact reply

/-- The pending call includes the actual suffix. Its callee and argument are
read after every preceding reply, even when the handler reentered CoreJS. -/
theorem AfterPrefix.reaches (before : AfterPrefix source display dispatch n (u :: rest) s)
    (checked : directInitializer? s u = some site) :
    Reaches source display dispatch (n + 2) site.id (site.withRest dispatch n rest)
      { s with region := site.id + 1 } := by
  obtain ⟨linked, pre, root, cut, ran⟩ := before.cut
  obtain ⟨env, x, f, arg, rfl, hit⟩ := suspend_checked ran checked rest
  exact ⟨linked, pre, env, x, .var f, [.var arg], rest, root, cut, hit⟩

/-- An ordered link preserves every finite prefix of successful calls and
completed ordinary units. The cursor and state stay shared, so the next
request observes writes made by earlier replies. -/
theorem OrderedLinks.afterPrefix (proof : OrderedLinks source candidate)
    (before : AfterPrefix source display dispatch n units s) :
    AfterPrefix candidate display dispatch n units s := by
  induction before with
  | start linked root =>
    obtain ⟨pair, ready, _, _, same, _⟩ := proof
    have eq := linked.equation.symm.trans (link_from_probe pair.before w display)
    simp only [Res.ok.injEq] at eq
    have root' := root
    rw [eq.2, ready] at root'
    rw [executableUnits, eq.1, OrderedRegion.sameUnits_capture same, eq.2, ready]
    exact .start (pair.after.forWorld w display) root'
  | runUnit _ ran ih => exact ih.runUnit ran
  | resume _ checked reply ih => exact ih.resume checked reply

/-- A normal reply gives the next cursor and factors both schedules through
the untouched suffix, whatever it does. A throw ends both at the handler's
state, without initializing the binding or executing any more units. -/
theorem OrderedLinks.prefixReplies (proof : OrderedLinks source candidate)
    (before : AfterPrefix source display dispatch n (u :: rest) s)
    (checked : directInitializer? s u = some site) :
    let reply := dispatch (n + 2) site.callee .undef [site.argument] { s with region := site.id + 1 }
    let full := fun p => ((link p >>= fun ms => run dispatch (n + 4) (unitsOf ms))
      (initialState w p.regions display))
    let both := fun outcome => full source = outcome ∧ full candidate = outcome
    (∀ v next, reply = .ok v next → ∃ after, site.pending.resume v next = .ok () after ∧
      AfterPrefix source display dispatch n rest after ∧ both (run dispatch (n + 4) rest after)) ∧
    (∀ e next, reply = .throw e next → both (.throw e next)) := by
  have hit := before.reaches checked
  dsimp only
  rw [hit.run, (proof.openCall hit).run]
  constructor
  · intro v next h
    have initialized : ∃ after, site.pending.resume v next = .ok () after := ⟨_, rfl⟩
    obtain ⟨after, init⟩ := initialized
    refine ⟨after, init, before.resume checked ?_, ?_⟩
    · simp only [OpenCall.invoke, TerminalCall.pending, M.bind_apply, h]
      exact init
    · simp [OpenCall.invoke, TerminalCall.withRest, M.bind_apply, h, init]
  · intro e next h
    simp [OpenCall.invoke, TerminalCall.withRest, M.bind_apply, h]

/-- A request reached in a successful evaluator prefix. The cursor and
checked initializer tie the reply contract to the actual linked schedule. -/
structure ReplyCheckpoint (p : Program) (display : Display)
    (dispatch : Nat → Call w) (n : Nat) where
  unit : LinkedUnit
  rest : List LinkedUnit
  state : State w
  site : TerminalCall
  before : AfterPrefix p display dispatch n (unit :: rest) state
  checked : directInitializer? state unit = some site

/-- Every possible response at one reached request preserves both linked
programs. A normal response resumes the checked continuation and exposes the
same actual suffix; a throw preserves the handler's state and stops there. -/
abbrev ReplyCheckpointContract (source candidate : Program) (display : Display)
    (dispatch : Nat → Call w) (n : Nat)
    (checkpoint : ReplyCheckpoint source display dispatch n) : Prop :=
  let reply := dispatch (n + 2) checkpoint.site.callee .undef [checkpoint.site.argument]
    { checkpoint.state with region := checkpoint.site.id + 1 }
  let full := fun p => ((link p >>= fun linked => run dispatch (n + 4) (unitsOf linked))
    (initialState w p.regions display))
  let both := fun outcome => full source = outcome ∧ full candidate = outcome
  (∀ v next, reply = .ok v next → ∃ after,
    checkpoint.site.pending.resume v next = .ok () after ∧
    AfterPrefix source display dispatch n checkpoint.rest after ∧
    both (run dispatch (n + 4) checkpoint.rest after)) ∧
  (∀ e next, reply = .throw e next → both (.throw e next))

/-- A finite successful prefix of direct initializer requests, with any number
of completed evaluator units between them. Each request records its actual
cursor and reply; the untouched tail is left for its caller. -/
inductive SuccessfulReplyPrefix (p : Program) (display : Display)
    (dispatch : Nat → Call w) (n : Nat) :
    List LinkedUnit → State w → List LinkedUnit → State w →
      List (ReplyCheckpoint p display dispatch n) → Prop where
  | stop {units s} (cursor : AfterPrefix p display dispatch n units s) :
      SuccessfulReplyPrefix p display dispatch n units s units s []
  | runUnit {u rest s next finalUnits finalState checkpoints}
      (cursor : AfterPrefix p display dispatch n (u :: rest) s)
      (ordinary : directInitializer? s u = none)
      (ran : run dispatch (n + 4) [u] s = .ok () next)
      (tail : SuccessfulReplyPrefix p display dispatch n rest next finalUnits finalState checkpoints) :
      SuccessfulReplyPrefix p display dispatch n (u :: rest) s finalUnits finalState checkpoints
  | reply {u rest s site v next after finalUnits finalState checkpoints}
      (cursor : AfterPrefix p display dispatch n (u :: rest) s)
      (checked : directInitializer? s u = some site)
      (response : dispatch (n + 2) site.callee .undef [site.argument]
        { s with region := site.id + 1 } = .ok v next)
      (resumed : site.pending.resume v next = .ok () after)
      (tail : SuccessfulReplyPrefix p display dispatch n rest after finalUnits finalState checkpoints) :
      SuccessfulReplyPrefix p display dispatch n (u :: rest) s finalUnits finalState
        (⟨u, rest, s, site, cursor, checked⟩ :: checkpoints)

/-- Ordered links preserve the response contract at every request in an
arbitrary finite successful prefix. The prefix may interleave ordinary
evaluator units; each later checkpoint therefore uses the state left by all
earlier callbacks and units. -/
theorem OrderedLinks.successfulReplyPrefix (proof : OrderedLinks source candidate)
    (trace : SuccessfulReplyPrefix source display dispatch n units s rest finalState checkpoints) :
    (∀ checkpoint, checkpoint ∈ checkpoints →
      ReplyCheckpointContract source candidate display dispatch n checkpoint) ∧
    AfterPrefix candidate display dispatch n rest finalState := by
  induction trace with
  | stop cursor => exact ⟨by simp, proof.afterPrefix cursor⟩
  | runUnit _ _ _ _ ih => exact ih
  | @reply u rest s site v next after finalUnits finalState checkpoints cursor checked response resumed tail ih =>
    have current := proof.prefixReplies cursor checked
    refine ⟨?_, ih.2⟩
    intro checkpoint member
    cases member with
    | head => exact current
    | tail _ member => exact ih.1 checkpoint member

/-- Outcomes and next cursors for two consecutive direct initializer requests.
The second request's state is the first reply's resumed state. -/
abbrev TwoPrefixReplyResult (source candidate : Program) (display : Display)
    (dispatch : Nat → Call w) (n : Nat) (u₂ : LinkedUnit) (rest : List LinkedUnit)
    (s : State w) (site₁ : TerminalCall) : Prop :=
  let reply₁ := dispatch (n + 2) site₁.callee .undef [site₁.argument]
    { s with region := site₁.id + 1 }
  let full := fun p => ((link p >>= fun linked => DirectCallSchedule.run dispatch (n + 4)
    (unitsOf linked)) (initialState w p.regions display))
  let both := fun outcome => full source = outcome ∧ full candidate = outcome
  (∀ e next, reply₁ = .throw e next → both (.throw e next)) ∧
  (∀ v₁ next₁, reply₁ = .ok v₁ next₁ → ∃ after₁,
    site₁.pending.resume v₁ next₁ = .ok () after₁ ∧
    AfterPrefix source display dispatch n (u₂ :: rest) after₁ ∧
    AfterPrefix candidate display dispatch n (u₂ :: rest) after₁ ∧
    ∀ site₂, directInitializer? after₁ u₂ = some site₂ →
      let reply₂ := dispatch (n + 2) site₂.callee .undef [site₂.argument]
        { after₁ with region := site₂.id + 1 }
      (∀ e next, reply₂ = .throw e next → both (.throw e next)) ∧
      (∀ v next, reply₂ = .ok v next → ∃ final,
        site₂.pending.resume v next = .ok () final ∧
        AfterPrefix source display dispatch n rest final ∧
        AfterPrefix candidate display dispatch n rest final ∧
        both (DirectCallSchedule.run dispatch (n + 4) rest final)))

/-- A first throw needs no evidence of reaching the second call. Only a
successful reply supplies the cursor at which to check the next operands. -/
theorem OrderedLinks.twoPrefixReplies (proof : OrderedLinks source candidate)
    {u₁ u₂ : LinkedUnit} {rest : List LinkedUnit} {s : State w} {site₁ : TerminalCall}
    (before : AfterPrefix source display dispatch n (u₁ :: u₂ :: rest) s)
    (checked₁ : directInitializer? s u₁ = some site₁) :
    TwoPrefixReplyResult source candidate display dispatch n u₂ rest s site₁ := by
  have first := proof.prefixReplies before checked₁
  refine ⟨first.2, ?_⟩
  intro v₁ next₁ reply₁
  obtain ⟨after₁, resumed, cursor, _⟩ := first.1 v₁ next₁ reply₁
  refine ⟨after₁, resumed, cursor, proof.afterPrefix cursor, ?_⟩
  intro site₂ checked₂
  have second := proof.prefixReplies cursor checked₂
  refine ⟨second.2, ?_⟩
  intro v next reply
  obtain ⟨final, resume, sourceCursor, run⟩ := second.1 v next reply
  exact ⟨final, resume, sourceCursor, proof.afterPrefix sourceCursor, run⟩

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
    next u cut =>
      have start := AfterPrefix.start (dispatch := dispatch) (n := n) (linked.forWorld w display) root
      change AfterPrefix _ _ _ _ (executableUnits linked) _ at start
      rw [cut] at start
      rw [← withRest_nil site dispatch n]
      apply start.reaches
      unfold directInitializer? at checked
      split at checked <;> try contradiction
      exact checked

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
