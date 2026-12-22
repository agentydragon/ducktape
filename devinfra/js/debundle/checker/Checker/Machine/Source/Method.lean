module

public import Checker.Machine.Sites
public import Checker.Source.Method

open EsmSplit

@[expose] public section

namespace Debundle.Checker.MachineSourceMethod

open CoreJS CoreJS.Machine ModuleFiles

variable {w : World}

/-- Only the outer method dispatch is open. Evaluating the base, looking
up the property and initializing the destination use the stock operations. -/
def initializer (call : Nat → Call w) (n : Nat) (env : Env) (dest name : CoreJS.Name) : M w Flow := do
  let base ← readVar env name
  let v ← SourceMethod.invokeWith (n + 5) (call (n + 3)) base
  initVar env dest v
  return .normal

/-- The methodKey frame performs GetValue. Evaluating the empty argument
list and entering callArgs consume two more ticks before dispatch. -/
private theorem afterBase (n : Nat) (env : Env) (dest : CoreJS.Name) (base : Val) :
    (Machine.run (n + 8) (.ret (.val base),
      [.methodBase env (.str "toString") [], .declStmt env .const dest]) >>= Ret.flow? : M w Flow) =
      (SourceMethod.invokeWith (n + 5) (Machine.call (n + 3)) base >>= fun v =>
        initVar env dest v >>= fun _ => pure .normal) := by
  let lookup := getProp (Machine.call (W := w) (n + 5)) base (.str "toString")
  let frames := [Frame.declStmt env .const dest]
  change ((Next.over frames <$> guarded (do pure (.args env [], [.callArgs (← lookup) base]))) >>=
    Machine.run (n + 5) >>= Ret.flow?) = _
  funext s
  simp only [SourceMethod.invokeWith, lookup, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases getProp (Machine.call (n + 5)) base (.str "toString") s with
  | ok method t => exact congrFun (MachineSites.applyCall env dest (Machine.call (n + 3) method base []) n) t
  | _ => rfl

/-- The complete result agrees, including failure during the receiver
read, a getter throw, exhaustion, an override or an unsuccessful store. -/
theorem stock (n : Nat) (env : Env) (dest name : CoreJS.Name) :
    (Machine.execStmt (n + 11) env (.decl .const dest (SourceMethod.expression name)) : M w Flow) =
      initializer Machine.call n env dest name := by
  let frames := [Frame.methodBase env (.str "toString") [], .declStmt env .const dest]
  change ((Next.over frames <$> guarded (do give (.val (← readVar env name)))) >>=
    Machine.run (n + 8) >>= Ret.flow?) = _
  funext s
  simp only [initializer, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases readVar env name s with
  | ok base t => exact congrFun (afterBase n env dest base) t
  | _ => rfl

def resume (call : Nat → Call w) (n id : Nat) (env : Env) (dest name : CoreJS.Name)
    (rest : List LinkedUnit) : M w Unit := do
  let _ ← inRegion id (initializer call n env dest name)
  Machine.runUnits (n + 11) rest

theorem run {s t : State w} {n : Nat} {pre : List LinkedUnit}
    (reached : Machine.runUnits (n + 11) pre s = .ok () t)
    (id : Nat) (env : Env) (dest name : CoreJS.Name) (rest : List LinkedUnit) :
    Machine.runUnits (n + 11) (pre ++ (id, .decl .const dest (SourceMethod.expression name), env) :: rest) s =
      resume Machine.call n id env dest name rest t := by
  rw [MachineExchange.append, M.bind_apply, reached, Machine.runUnits, stock]
  rfl

/-- A getter may mutate the heap. Authenticate the intrinsic in that
successor and bind the result there before returning to the root region.
The suffix can still throw, run out of fuel or schedule jobs. -/
theorem source {p : CallableReceiver.Plan} {tree : Readback} (view : LiveClosureSource.View p tree)
    {n id : Nat} {env : Env} {dest name : CoreJS.Name} {s t u : State w} {a : Addr} {text : String}
    (receiver : readVar env name {s with region := id + 1} = .ok (.obj a) {s with region := id + 1})
    (method : getProp (Machine.call (n + 5)) (.obj a) (.str "toString") {s with region := id + 1} =
      .ok (.obj functionToString) t)
    (reply : LiveClosureSource.dispatchWith view (n + 3) (.obj functionToString) (.obj a) [] t =
      .ok (.str text) t)
    (stored : initVar env dest (.str text) t = .ok () u) (rest : List LinkedUnit) :
    resume (LiveClosureSource.dispatchWith view) n id env dest name rest s =
      Machine.runUnits (n + 11) rest {u with region := 0} := by
  simp only [resume, inRegion, modifyState, initializer, SourceMethod.invokeWith,
    M.bind_apply, receiver, method, reply, stored]
  rfl

end Debundle.Checker.MachineSourceMethod

end
