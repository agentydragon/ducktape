module

public import Operations.ArgumentSource

public section

namespace EsmSplit.Approaches.Operations.ReturnArgument

open CoreJS ModuleFiles LiveClosureSource ArgumentSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- At a returned direct call, one prefix expression and the binary
argument use three ticks. The callee still gets the recursive dispatcher.
Insufficient fuel or any other shape stays with the existing return rule. -/
def site (source : Option (View p tree)) : RecursiveSource.ReturnSite W :=
  fun next fuel env expr =>
    match fuel, expr with
    | n + 3, .call f (first :: .binary op l r :: rest) =>
      let c : Site := ⟨f, [first], op, l, r, rest⟩
      c.invokeWith next source env n
    | _, _ => callSite next fuel env expr

theorem site_stock :
    site (W := W) (p := p) (tree := tree) none = callSite := by
  funext next fuel env expr
  unfold site
  split
  · rw [invokeWith_stock]
    rfl
  · rfl

def call (source : Option (View p tree)) : Nat → Call W :=
  RecursiveSource.callWith (site source) source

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
