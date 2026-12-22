module

public import Operations.Machine.Scope.Basic
public import EsmSplit.CoreJS.Transformation.Initializer.InitializerClosure
public import EsmSplit.CoreJS.Machine.MachineExpression
import EsmSplit.CoreJS.Machine.MachineCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineInitializerWrapper

open CoreJS CoreJS.Machine CoreJS.InitializerCallBody

variable {w : World} {s t : State w} {env caller : Env} {body candidate : Expr}

/-- Execute the original expression in its source scope with the return
frames the actual wrapper installed. A pause can expose these frames. -/
def bodyRun (n : Nat) (env closed : Env) (body : Expr) : M w Val :=
  Machine.run n (.expr env body, [.retStmt, .stmtsRest closed []]) >>= Ret.flow? >>= Flow.functionResult

theorem dispatch (h : ClosureAt s env body caller candidate) (scope : MachineScope.Scoped body) (n : Nat) :
    Machine.call (n+3) (.obj h.addr) .undef [] s = bodyRun n env h.closed body s := by
  rw [Machine.call_local h.found h.plain h.code rfl rfl (n+2) .undef []]
  change (enterFunction (returnArrow h.display body) h.closed .undef [] >>= fun inner =>
    Machine.run (n+2) (.stmts inner [.ret body], []) >>= Ret.flow? >>= Flow.functionResult) s = _
  have enter : (enterFunction (returnArrow h.display body) h.closed .undef [] : M w Env) = pure h.closed := by
    cases h.closed
    rfl
  rw [enter, pure_bind]
  change bodyRun n h.closed h.closed body s = _
  unfold bodyRun
  rw [scope h.captures (k := [.retStmt, .stmtsRest h.closed []])
    (l := [.retStmt, .stmtsRest h.closed []]) ⟨fun _ _ => rfl, fun _ _ => rfl⟩]

theorem expression (h : ClosureAt s env body caller candidate) (scope : MachineScope.Scoped body) (n : Nat) :
    MachineScope.evaluate (n+8) caller candidate s = bodyRun n env h.closed body s := by
  conv => lhs; rw [h.shape]
  rw [MachineScope.evaluate, M.bind_apply,
    (Evaluates.beforeArguments (.named h.bound) [] [] (n+5)).1, ← M.bind_apply]
  change ((Next.over [] <$> guarded (do give (.val (← Machine.call (n+3) (.obj h.addr) .undef [])))) >>=
    Machine.run (n+3) >>= Ret.val?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, dispatch h scope]
  cases bodyRun n env h.closed body s <;> rfl

/-- A returning source expression and its wrapper agree at one common
budget, including all heap, world and queued-job effects. -/
theorem returning (h : ClosureAt s env body caller candidate) (scope : MachineScope.Scoped body)
    {cost : Nat} {v : Val} (done : Evaluates s env body cost v t) (n : Nat) :
    MachineScope.evaluate (n+3+cost+8) caller candidate s = .ok v t ∧
    MachineScope.evaluate (n+3+cost+8) env body s = .ok v t := by
  constructor
  · rw [expression h scope, bodyRun]
    simp only [M.bind_apply]
    rw [done _ (n+3)]
    rfl
  · rw [show n+3+cost+8 = n+11+cost by omega, MachineScope.evaluate, M.bind_apply, done]
    rfl

/-- A direct await records the very frames added by the wrapper, even
with identical environments. Free-name agreement alone does not suffice. -/
theorem await_saves_frames (s : State w) (env : Env) (k : List Frame) :
    Machine.run 7 (.expr env (.prim .awaitValue [.num 0]), k) s =
      .ok (.paused (.num 0) k) s := by
  rfl

end EsmSplit.Approaches.Operations.MachineInitializerWrapper

end
