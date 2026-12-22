module

public import Checker.Machine.Outer.Basic
public import Checker.PresentedCall
import EsmSplit.CoreJS.Machine.MachineCall
import EsmSplit.CoreJS.RetainedCallback

open EsmSplit

@[expose] public section

namespace Debundle.Checker.StartupPresentation

open CoreJS CoreJS.Machine ModuleFiles

variable {w : World} {p : CallableReceiver.Plan} {tree : Readback} {key : SourcePresentation.Key}

namespace Helper

def expression (x : CoreJS.Name) := Expr.callMethod (.var x) (.str "toString") []

/-- A getter runs with the stock hooks. Only the final method dispatch
can consult the presentation, in the state the getter left behind. -/
def body (next : Nat → Call w) (n : Nat) (env : Env) (x : CoreJS.Name) : M w Val := do
  let base ← readVar env x
  let method ← getProp (Machine.call (n+5)) base (.str "toString")
  next (n+3) method base []

private theorem afterBase (n : Nat) (env : Env) (base : Val) :
    (((Machine.run (n+8) (.ret (.val base),
      [.methodBase env (.str "toString") [], .retStmt, .stmtsRest env []]) >>= Ret.flow?) >>=
        Flow.functionResult) : M w Val) =
      (getProp (Machine.call (n+5)) base (.str "toString") >>= fun method =>
        Machine.call (n+3) method base []) := by
  let lookup := getProp (Machine.call (W := w) (n+5)) base (.str "toString")
  let frames := [Frame.retStmt, .stmtsRest env []]
  change (((Next.over frames <$> guarded (do pure (.args env [], [.callArgs (← lookup) base]))) >>=
    Machine.run (n+5) >>= Ret.flow?) >>= Flow.functionResult) = _
  funext s
  simp only [lookup, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases getProp (Machine.call (n+5)) base (.str "toString") s with
  | ok method t => exact RetainedCallback.returning (Machine.call (n+3) method base []) env n t
  | _ => rfl

/-- A return inside a statement list has two frames left at dispatch.
Three ticks suffice to unwind either a value or an exception. -/
theorem stock (n : Nat) (env : Env) (x : CoreJS.Name) :
    (((Machine.run (n+12) (.stmts env [.ret (expression x)], []) >>= Ret.flow?) >>=
      Flow.functionResult) : M w Val) = body Machine.call n env x := by
  let frames := [Frame.methodBase env (.str "toString") [], .retStmt, .stmtsRest env []]
  change (((Next.over frames <$> guarded (do give (.val (← readVar env x)))) >>=
    Machine.run (n+8) >>= Ret.flow?) >>= Flow.functionResult) = _
  funext s
  simp only [body, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases readVar env x s with
  | ok base t => exact congrFun (afterBase n env base) t
  | _ => rfl

/-- Select a live ordinary closure. Keep its actual parameter list,
closed scope, receiver and arguments, including any implicit bindings. -/
def find? (s : State w) (a : Addr) (this : Val) (args : List Val) (n : Nat) :
    Option { run : (Nat → Call w) → Res w Val //
      run Machine.call = Machine.call (n+13) (.obj a) this args s } := do
  match found : s.objAt a with
  | some o =>
    if plain : o.proxy = none then
      match code : o.code with
      | some (.closure (.mk name .normal false params [.ret (.callMethod (.var x) (.str k) [])] site) closed []) =>
        let ⟨right⟩ ← SyntaxMatch.scalarEq k "toString"
        let f := Func.mk name .normal false params [.ret (expression x)] site
        return ⟨fun next => (enterFunction f closed this args >>= fun env => body next n env x) s, by
          rw [right] at code
          rw [Machine.call_local found plain code rfl rfl (n+12) this args]
          change _ = (enterFunction f closed this args >>= fun env =>
            (Machine.run (n+12) (.stmts env [.ret (expression x)], []) >>= Ret.flow?) >>=
              Flow.functionResult) s
          simp only [stock]⟩
      | _ => none
    else none
  | none => none

/-- Short budgets and all other callees use the original machine call. -/
def invoke (next : Nat → Call w) (fuel : Nat) : Call w := fun callee this args s =>
  match fuel, callee with
  | n+13, .obj a =>
    match find? s a this args n with
    | some run => run.val next
    | none => Machine.call (n+13) (.obj a) this args s
  | _, _ => Machine.call fuel callee this args s

theorem invoke_stock : invoke (w := w) Machine.call = Machine.call := by
  funext fuel callee this args s
  unfold invoke
  split
  · split
    · rename_i candidate _
      exact candidate.property
    · rfl
  · rfl

end Helper

/-- Run the linked declarations with the supplied display. The outer hook
sees only direct calls. Jobs keep the stock machine dispatcher. -/
def machineRun (v : Option (Evidence p tree key)) (w : World) (d : Display) (fuel : Nat)
    (program : Program) : Res w Unit :=
  (do
    let units := unitsOf (← link program)
    MachineOuter.run (Helper.invoke (dispatchWith Machine.call v)) fuel units
    Machine.drainJobs fuel fuel) (initialState w program.regions d)

theorem machineRun_stock (w : World) (d : Display) (fuel : Nat) (program : Program) :
    machineRun (p := p) (tree := tree) (key := key) none w d fuel program =
      Machine.runProgram w d fuel program := by
  have disabled : dispatchWith (W := w) (p := p) (tree := tree) (key := key) Machine.call none =
      Machine.call := rfl
  simp only [machineRun, disabled, Helper.invoke_stock, MachineOuter.run_machine, Machine.runProgram]

theorem machineRun_unique {other : Readback} (v : Evidence p tree key) (u : Evidence p other key) :
    machineRun (some v) = machineRun (some u) := by
  funext w d fuel program
  unfold machineRun
  rw [dispatch_unique v u Machine.call]

end Debundle.Checker.StartupPresentation

end
