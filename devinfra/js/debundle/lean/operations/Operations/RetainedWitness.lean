module

public import Operations.MachineDirectCall
public import Operations.Schedule
public import EsmSplit.CoreJS.VisibleCallback
public import EsmSplit.CoreJS.HostDispatchClient

@[expose] public section

namespace EsmSplit.Approaches.Operations.RetainedWitness

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.RetainedCallback

/-- Keep the supplied slot and forward the actual callback outcome. -/
def host : World :=
  { ThrowingRegistration.host with talk := fun
    | .host "register" _ [.handle k] false, _ => (.call (.handle k) (.prim .undef) [], some k)
    | .threw e, st => (.throw e, st)
    | msg, st => ThrowingRegistration.host.talk msg st }

variable {source candidate : Program} {id n k : Nat} {a result : Addr} {env : Env}

def site (id : Nat) (a result : Addr) : TerminalCall :=
  ⟨id, .host "register", .obj a, result⟩

/-- Resolve both bindings after the actual prefix. The captured suffix
stays attached to the reached registration, including on reentry. -/
theorem reached (linked : CheckedLink source host []) {pre rest : List LinkedUnit} {before : State host}
    (root : linked.ready.region = 0)
    (units : executableUnits linked = pre ++
      (id, .decl .const "result" (.call (.host "register") [.var "callback"]), env) :: rest)
    (prefixRun : runUnits (n + 4) pre linked.ready = .ok () before)
    (argument : linkedValue before env "callback" = some (.obj a))
    (target : env.vars.lookup "result" = some result) :
    Reaches source [] callFn (n + 2) id ((site id a result).withRest callFn n rest)
      { before with region := id + 1 } := by
  refine ⟨linked, pre, env, "result", .host "register", [.var "callback"], rest, root, units, ?_⟩
  have input := read_linked (s := { before with region := id + 1 }) (env := env)
    (x := "callback") (v := .obj a) argument
  have pure_apply {α : Type} (v : α) (s : State host) : (pure v : M host α) s = .ok v s := rfl
  rw [← DirectCallSchedule.run_callFn] at prefixRun
  simp only [suspend, prefixRun, M.bind_apply, pure_apply, modifyState,
    evalExpr, evalArgs, Expr.argument, Bool.false_eq_true, ↓reduceIte, input, initVar, target]
  simp only [site, TerminalCall.withRest, TerminalCall.pending, bind_assoc, List.append_nil]

/-- Use the real schedule check, handoff and single callback execution.
A callback throw preserves its successor and skips the suffix. A normal
reply starts the suffix in the updated state. Only a completion or throw
of that suffix discharges the corresponding whole-program claim. -/
theorem runs {rest : List LinkedUnit} {s handed next : State host} {o : Obj} {p : Primitive} {raised : Bool}
    (accepted : (checkMoveSchedule [] source candidate).isOk = true)
    (hit : Reaches source [] callFn (n + 3) id ((site id a result).withRest callFn (n + 1) rest) s)
    (route : hostFallback s "register" a) (allocated : s.objAt a = some o)
    (sent : toW (.obj a) s = .ok (.handle k) handed)
    (called : startupRequest (n + 1) (.call (.handle k) (.prim .undef) []) (withHostState handed (some k)) =
      if raised then .throw p.val next else .ok (.value (.prim p)) next) :
    let both := fun outcome => runProgram host [] (n + 5) source = outcome ∧
      runProgram host [] (n + 5) candidate = outcome
    if raised then both (.throw p.val next)
    else
      let tail := runUnits (n + 5) rest { next.assign result p.val with region := 0 }
      (∀ t, tail = .ok () t → both (.ok () t)) ∧
      (∀ e t, tail = .throw e t → both (.throw e t)) := by
  have links := checkMoveSchedule_ordered [] source candidate accepted
  obtain ⟨_, _, actual, _, normal, abrupt⟩ :=
    links.retainedReplies (site := site id a result) (rest := rest) (n := n + 1) hit rfl rfl route allocated
  rw [sent] at actual
  cases actual
  cases raised
  · refine (normal p.val next ?_).2.2.2
    refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
      (args := []) (next := next) (result := .ok (.value (.prim p))) rfl ?_ rfl (.done rfl rfl)
    simp only [attempt, called, Bool.false_eq_true, ↓reduceIte]
  · apply abrupt p.val next
    have reported : toldOf (.error p.val) next = .ok (.threw (.prim p)) next := by cases p <;> rfl
    refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
      (args := []) rfl ?_ reported (.threw rfl rfl)
    simp only [attempt, called, ↓reduceIte]

/-- Transfer the actual handoff and reentry to both ordered machine runs.
Only a normal reply initializes the binding and checkpoints the suffix. -/
theorem machineRuns {c : MachineSites.Cut host n .host} {handed next : State host}
    {p : Primitive} {raised : Bool}
    (ev : OrderedMachine.Evidence source candidate)
    (l : CheckedLink source host []) (r : CheckedLink candidate host [])
    (hit : MachineSites.Reached source [] c)
    (callee : c.callee = .host "register") (arg : c.argument = .obj a)
    (route : hostFallback c.atCall "register" a)
    (sent : toW (.obj a) c.atCall = .ok (.handle k) handed)
    (called : machineRequest (n + 3) (.call (.handle k) (.prim .undef) []) (withHostState handed (some k)) =
      if raised then .throw p.val next else .ok (.value (.prim p)) next) :
    let both := fun outcome => Machine.runProgram host [] (n + 15) source = outcome ∧
      Machine.runProgram host [] (n + 15) candidate = outcome
    if raised then both (.throw p.val next)
    else both (MachineSites.checkpoint (n + 15) (Machine.runUnits (n + 15) c.rest (c.after p.val next))) := by
  have same := ev.run l r (n + 15) (.inl (by omega))
  have dispatch := MachineDirectCall.dispatch callee arg route sent
  let msg := Told.host "register" (.prim .undef) [.handle k] false
  cases raised
  · have reply : MachineReply k (n + 4) msg handed (.ok p.val) next := by
      refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
        (args := []) (next := next) (result := .ok (.value (.prim p))) rfl ?_ rfl (.done rfl rfl)
      simp only [attempt, called, Bool.false_eq_true, ↓reduceIte]
    have ran : c.production = .ok p.val next := dispatch.trans reply.converse
    change Machine.runProgram host [] (n + 15) source = _ ∧ Machine.runProgram host [] (n + 15) candidate = _
    rw [← same, hit.program, ran]
    exact ⟨rfl, rfl⟩
  · have reported : toldOf (.error p.val) next = .ok (.threw (.prim p)) next := by cases p <;> rfl
    have reply : MachineReply k (n + 4) msg handed (.error p.val) next := by
      refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
        (args := []) rfl ?_ reported (.threw rfl rfl)
      simp only [attempt, called, ↓reduceIte]
    have ran : c.production = .throw p.val next := dispatch.trans reply.converse
    have first := (hit.thrown ran).2
    exact ⟨first, same.symm.trans first⟩

end EsmSplit.Approaches.Operations.RetainedWitness

end
