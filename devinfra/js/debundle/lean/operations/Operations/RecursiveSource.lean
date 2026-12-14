module

public import Operations.LiveClosureSource

public section

namespace EsmSplit.Approaches.Operations.RecursiveSource

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- Enter the existing expression rule only for a single returned expression.
Three ticks pay for the statement list, return and root expression. -/
private def body (next : Call W) : Nat → Env → List CoreJS.Stmt → M W Flow
  | n + 3, env, [.ret e] =>
    continueBody (Flow.ret <$> callSite next n env e) (execStmts (n + 2) env [])
  | n, env, ss => execStmts n env ss

private theorem body_stock (n : Nat) :
    body (W := W) (callFn (n - 3)) n = execStmts n := by
  funext env ss
  unfold body
  split
  · simp only [Nat.succ_sub_succ_eq_sub, Nat.sub_zero, callSite_stock, execStmts, execStmt]
  · rfl

/-- Keep ordinary dispatch in charge of proxy resolution, closure selection,
deferred calls and conversations. Only a normal local body gets the next call. -/
private def route (source : Option (View p tree)) (n : Nat) (next : Call W) : Call W :=
  fun callee this args =>
    match callee with
    | .obj a =>
      let regular := dispatchCall (fun x => x)
        (fun f => runLocalCall (if f.kind = .normal then body next n else execStmts n) f)
        (converse n) callee this args
      match source, this with
      | some view, .obj addr => if a = functionToString then LiveClosureSource.read view addr else regular
      | _, _ => regular
    | _ => callFn (n + 1) callee this args

def call (source : Option (View p tree)) : Nat → Call W
  | 0 => callFn 0
  | n + 1 => route source n (call source (n - 3))
termination_by n => n

theorem call_stock (n : Nat) :
    call (W := W) (p := p) (tree := tree) none n = callFn n := by
  induction n using Nat.strongRecOn with
  | ind n ih =>
    cases n with
    | zero => rw [call]
    | succ n =>
      rw [call, ih (n - 3) (by omega)]
      funext callee this args
      cases callee <;> simp only [route, body_stock, ite_self] <;> rfl

theorem run_stock (d : Display) (n : Nat) (program : Program) :
    run (call (p := p) (tree := tree) none) d n program = runProgram W d n program := by
  rw [show call (W := W) (p := p) (tree := tree) none = callFn from funext call_stock]
  exact LiveClosureSource.run_stock W d n program

theorem intrinsic (view : View p tree) (n : Nat) (addr : Addr) (args : List Val) :
    call (some view) (n + 1) (.obj functionToString) (.obj addr) args =
      dispatch view (n + 1) (.obj functionToString) (.obj addr) args := by
  rw [call]
  simp only [route, dispatch, ↓reduceIte]

end EsmSplit.Approaches.Operations.RecursiveSource

end
