module

public import Operations.ArgumentSource

public section

namespace EsmSplit.Approaches.Operations.ReturnArgument

open CoreJS ModuleFiles LiveClosureSource ArgumentSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- A returned binary uses the current expression depth. At a returned
direct call, one prefix expression and the binary
argument use three ticks. The callee still gets the recursive dispatcher.
Insufficient fuel or any other shape stays with the existing return rule. -/
def site (source : Option (View p tree)) : RecursiveSource.ReturnSite W :=
  fun next fuel env expr =>
    match fuel, expr with
    | n, .binary op l r => ImplicitSource.checked source n env op l r
    | n + 3, .call f (first :: .binary op l r :: rest) =>
      let c : Site := ⟨f, [first], op, l, r, rest⟩
      c.invokeWith next source env n
    | _, _ => callSite next fuel env expr

theorem site_stock :
    site (W := W) (p := p) (tree := tree) none = callSite := by
  funext next fuel env expr
  unfold site
  split
  · rw [ImplicitSource.checked_eq, ImplicitSource.stock]
    rfl
  · rw [invokeWith_stock]
    rfl
  · rfl

def call (source : Option (View p tree)) : Nat → Call W :=
  RecursiveSource.callWith (site source) source

/-- An ordinary wrapper returning a binary expression enters its real
scope before evaluating either operand. This also covers throws and stops. -/
theorem call_binary (view : View p tree) {s : State W} {addr o name params op l r key closed}
    (found : s.objAt addr = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal false params [.ret (.binary op l r)] key) closed []))
    (args : List Val) (n : Nat) :
    call (some view) (n + 4) (.obj addr) .undef args s =
      (enterFunction (.mk name .normal false params [.ret (.binary op l r)] key) closed .undef args >>=
        fun env => ImplicitSource.binary (some view) n env op l r) s := by
  rw [call, RecursiveSource.call_return (site (some view)) (some view) found plain code args n]
  simp only [site, ImplicitSource.checked_eq]

/-- Once entry binds the argument, `return fn + ""` runs the conversion
from that state with exactly that receiver. In particular the ordinary path
can use `ImplicitSource.ordinary_exact`; an override takes its own path. -/
theorem wrapper (view : View p tree) {s t : State W} {addr o name x key closed arg env}
    (found : s.objAt addr = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure
      (.mk name .normal false [x] [.ret (.binary .add (.var x) (.str ""))] key) closed []))
    (entered : enterFunction (.mk name .normal false [x] [.ret (.binary .add (.var x) (.str ""))] key)
      closed .undef [arg] .undef s = .ok env t)
    (bound : readVar env x t = .ok arg t) (n : Nat) :
    call (some view) (n + 5) (.obj addr) .undef [arg] s =
      applyBinary (RecursiveSource.call (some view) (n + 1)) .add arg (.str "") t := by
  rw [call_binary view found plain code [arg] (n + 1), M.bind_apply, entered]
  simp only [ImplicitSource.binary, ImplicitSource.operands, evalExpr, M.bind_apply, bound]
  rfl

theorem call_stock (n : Nat) :
    call (W := W) (p := p) (tree := tree) none n = callFn n := by
  rw [call, site_stock]
  exact RecursiveSource.call_stock n

theorem run_stock (d : Display) (fuel : Nat) (program : Program) :
    run (call (p := p) (tree := tree) none) d fuel program = runProgram W d fuel program := by
  rw [call, site_stock]
  exact RecursiveSource.run_stock d fuel program

end EsmSplit.Approaches.Operations.ReturnArgument

end
