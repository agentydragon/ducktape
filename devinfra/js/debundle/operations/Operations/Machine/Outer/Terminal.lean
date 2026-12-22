module

public import Operations.Machine.Outer.Rows
public import EsmSplit.CoreJS.TerminalCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {d : Display} {s : State w}
  {id : Nat} {env : Env} {x f arg : Name} {callee value : Val}

open CoreJS.Machine in
private theorem readStep {a : Name} {v : Val} (read : readVar env a s = .ok v s)
    (k : List Frame) (n : Nat) :
    seek (n+1) (.expr env (.var a), k) s = seek n (.ret (.val v), k) s := by
  have next : Machine.step (Machine.hooks w n) (.expr env (.var a), k) s = .ok (.ret (.val v), k) s :=
    SharedPrefix.value_ok read k
  rw [seek]
  simp only [Config.stop?, Config.finished?, Config.pause?, boundary, next]

/-- Stop before reading the argument. A failed GetValue here must never
reach the outer handler. -/
theorem seekArgument (fn : readVar env f s = .ok callee s) (x arg : Name) (n : Nat) :
    inspectStmt (n+5) env (.decl .const x (.call (.var f) [.var arg])) s =
      seek n (.expr env (.var arg), [.argHead env false [], .callArgs callee .undef,
        .declStmt env .const x]) s := by
  let dest := Machine.Frame.declStmt env .const x
  change seek (n+3) (.expr env (.var f), [.callCallee env [.var arg], dest]) s = _
  rw [readStep fn]
  rfl

/-- Nine steps reach the outer call. Dispatch spends the tenth, even
when no budget remains for the return or throw. -/
theorem inspectLexical (fn : readVar env f s = .ok callee s) (input : readVar env arg s = .ok value s)
    (x : Name) (n : Nat) :
    inspectStmt (n+10) env (.decl .const x (.call (.var f) [.var arg])) s =
      .atCall ⟨.bindResult env x, callee, [value]⟩ n s := by
  rw [seekArgument fn x arg (n+5)]
  rw [readStep input]
  rfl

private theorem compatible_of_supported {us vs : List LinkedUnit} (same : SameUnits us vs)
    (ok : us.all (fun u => supported u.stmt) = true) : compatible us vs = true := by
  induction same with
  | nil => rfl
  | cons _ _ ih =>
    simp only [List.all_cons, Bool.and_eq_true] at ok
    simp only [compatible, ok.1, Bool.or_true, Bool.true_and, ih ok.2]

/-- Execute every linked row with the given outer-call dispatcher.
The result precedes the job checkpoint. -/
def linkedRun (p : Program) (d : Display) (dispatch : Nat → Call w) (fuel : Nat) : Res w Unit :=
  (link p >>= fun ms => run dispatch fuel (unitsOf ms)) (initialState w p.regions d)

/-- One check on the captured statements suffices to restore every
original scope and inert declaration around a reached request. -/
theorem Hit.linked {dispatch : Nat → Call w} {fuel : Nat} {l : CheckedLink p w d}
    {a : Pending} (hit : Hit dispatch fuel l a s)
    (ok : (executableUnits l).all (fun u => supported u.stmt) = true) :
    linkedRun p d dispatch fuel = a.invoke dispatch fuel s := by
  have scopes := compatible_of_supported (captured (OrderedMachine.active l)) ok
  rw [linkedRun, M.bind_apply, l.equation]
  exact (full dispatch l fuel l.ready_root scopes).symm.trans hit.factor

/-- Factor the complete linked rows, including hoisted declarations, at
the same pending request. No scope-compatibility premise is needed. -/
theorem Hit.terminal {dispatch : Nat → Call w} {fuel : Nat} {l : CheckedLink p w d}
    {a : Pending} (hit : Hit dispatch fuel l a s)
    (row : executableUnits l = [(id, .decl .const x (.call (.var f) [.var arg]), env)]) :
    linkedRun p d dispatch fuel = a.invoke dispatch fuel s := by
  apply hit.linked
  simp [row, LinkedUnit.stmt, supported, MachineScope.Args.check, MachineScope.check, Expr.argument]

/-- The handler sees the actual remaining fuel. Its successor state
supplies the store for the declaration, even if it changed the result
cell. Abrupt replies skip the assignment and region reset. -/
theorem terminalSchedules (links : OrderedLinks p q) (l : CheckedLink p w d)
    (row : executableUnits l = [(id, .decl .const x (.call (.var f) [.var arg]), env)])
    (fn : readVar env f {l.ready with region := id + 1} = .ok callee {l.ready with region := id + 1})
    (input : readVar env arg {l.ready with region := id + 1} = .ok value {l.ready with region := id + 1})
    {result : Addr} (dest : env.vars.lookup x = some result)
    (dispatch : Nat → Call w) (n : Nat) :
    let start := {l.ready with region := id + 1}
    let a : Pending := ⟨id, ⟨.bindResult env x, callee, [value]⟩, n+5, []⟩
    let reply := dispatch (n+5) callee .undef [value] start
    let endState := reply.bindM fun v t => .ok () {t.assign result v with region := 0}
    (∃ r : CheckedLink q w d, Hit dispatch (n+15) l a start ∧ Hit dispatch (n+15) r a start) ∧
    linkedRun p d dispatch (n+15) = endState ∧ linkedRun q d dispatch (n+15) = endState := by
  intro start a reply endState
  have left : Hit dispatch (n+15) l a start :=
    ⟨by omega, [], _, _, l.ready, row, rfl, inspectLexical fn input x (n+5)⟩
  obtain ⟨r⟩ : Nonempty (CheckedLink q w d) := by
    obtain ⟨pair, _⟩ := links
    exact ⟨pair.after.forWorld w d⟩
  have right := left.transfer links r
  have both := (aligned links l r).1.symm.trans row
  suffices finish : a.invoke dispatch (n+15) start = endState from
    ⟨⟨r, left, right⟩, (left.terminal row).trans finish, (right.terminal both).trans finish⟩
  rw [Pending.invoke, Pending.reply (by change 3 ≤ n+5; omega)]
  simp only [a, endState, reply, Use.accept, initVar, dest, M.bind_apply, run]
  cases dispatch (n+5) callee .undef [value] start <;> rfl

/-- One source check recovers both hits, including the destination of the
suspended declaration. Neither a target search nor a handler run is required. -/
theorem checkedTerminal (links : OrderedLinks p q) {l : CheckedLink p World.probe []}
    {site : TerminalCall} (checked : terminalCall? l = some site) (d : Display)
    (dispatch : Nat → Call w) (n : Nat) :
    let start := {linkState w d l.ready with region := site.id + 1}
    let reply := dispatch (n+5) site.callee .undef [site.argument] start
    let finish := reply.bindM fun v t => .ok () {t.assign site.result v with region := 0}
    (∃ (r : CheckedLink q w d) (env : Env) (x : Name),
      let a : Pending := ⟨site.id, ⟨.bindResult env x, site.callee, [site.argument]⟩, n+5, []⟩
      env.vars.lookup x = some site.result ∧ Hit dispatch (n+15) (l.forWorld w d) a start ∧
        Hit dispatch (n+15) r a start) ∧
    linkedRun p d dispatch (n+15) = finish ∧ linkedRun q d dispatch (n+15) = finish := by
  unfold terminalCall? at checked
  rw [ite_eq_left l.ready_root] at checked
  split at checked <;> try contradiction
  next u row =>
    unfold directInitializer? at checked
    split at checked <;> try contradiction
    next id x f arg env =>
      split at checked <;> try contradiction
      next callee value result fn input dest =>
        split at checked <;> try contradiction
        cases checked
        obtain ⟨⟨r, left, right⟩, runs⟩ :=
          terminalSchedules links (l.forWorld w d) (callee := callee) (value := value) row
            (read_linked fn) (read_linked input) dest dispatch n
        exact ⟨⟨r, env, x, dest, left, right⟩, runs⟩

end EsmSplit.Approaches.Operations.MachineOuter

end
