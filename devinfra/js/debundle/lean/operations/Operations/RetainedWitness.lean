module

public import Operations.Schedule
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

/-- A host literal needs no binding lookup. Resolve the imported argument
and initializer target from the actual captured unit. -/
theorem reached (linked : CheckedLink source host [])
    (root : linked.ready.region = 0)
    (units : executableUnits linked =
      [(id, .decl .const "result" (.call (.host "register") [.var "callback"]), env)])
    (argument : linkedValue linked.ready env "callback" = some (.obj a))
    (target : env.vars.lookup "result" = some result) (n : Nat) :
    Reaches source [] callFn (n + 2) id ((site id a result).withRest callFn n [])
      { linked.ready with region := id + 1 } := by
  refine ⟨linked, [], env, "result", .host "register", [.var "callback"], [], root, units, ?_⟩
  have input := read_linked (s := { linked.ready with region := id + 1 }) (env := env)
    (x := "callback") (v := .obj a) argument
  have pure_apply {α : Type} (v : α) (s : State host) : (pure v : M host α) s = .ok v s := rfl
  simp only [suspend, DirectCallSchedule.run, List.foldr_nil, M.bind_apply, pure_apply, modifyState,
    evalExpr, evalArgs, Expr.argument, Bool.false_eq_true, ↓reduceIte, input, initVar, target]
  rfl

/-- Use the real schedule check, handoff and single callback execution.
An abrupt callback keeps its effects and leaves the initializer pending. -/
theorem runs {s handed next : State host} {o : Obj} {p : Primitive} {raised : Bool}
    (accepted : (checkMoveSchedule [] source candidate).isOk = true)
    (hit : Reaches source [] callFn (n + 3) id ((site id a result).withRest callFn (n + 1) []) s)
    (route : hostFallback s "register" a) (allocated : s.objAt a = some o)
    (sent : toW (.obj a) s = .ok (.handle k) handed)
    (called : invoke (n + 1) k (withHostState handed (some k)) =
      if raised then .throw p.val next else .ok (.value (.prim p)) next) :
    let outcome : Res host Unit := if raised then .throw p.val next
      else .ok () { next.assign result p.val with region := 0 }
    runProgram host [] (n + 5) source = outcome ∧ runProgram host [] (n + 5) candidate = outcome := by
  have links := checkMoveSchedule_ordered [] source candidate accepted
  obtain ⟨_, _, actual, _, normal, abrupt⟩ :=
    links.retainedReplies (site := site id a result) (rest := []) (n := n + 1) hit rfl rfl route allocated
  rw [sent] at actual
  cases actual
  unfold invoke at called
  cases raised
  · apply (normal p.val next ?_).2.2.2.1 _ rfl
    refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
      (args := []) (next := next) (result := .ok (.value (.prim p))) rfl ?_ rfl (.done rfl rfl)
    simp only [attempt, called, Bool.false_eq_true, ↓reduceIte]
  · apply abrupt p.val next
    have reported : toldOf (.error p.val) next = .ok (.threw (.prim p)) next := by cases p <;> rfl
    refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
      (args := []) rfl ?_ reported (.threw rfl rfl)
    simp only [attempt, called, ↓reduceIte]

end EsmSplit.Approaches.Operations.RetainedWitness

end
