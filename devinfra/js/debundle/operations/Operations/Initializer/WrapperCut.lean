module

public import Operations.Initializer.Readback
public import Operations.Machine.CallBoundary
public import Operations.Machine.InitializerWrapper
import Operations.Machine.Scope.Check

@[expose] public section

namespace EsmSplit.Approaches.Operations.InitializerWrapperCut

open CoreJS CoreJS.LinkedBehavior MachineCallBoundary MachineInitializerWrapper

/-- Replacing the actual dispatch at a reached declaration keeps the
destination, suffix, checkpoint and remaining job budget. -/
theorem program {p : Program} {w : World} {d : Display} {n : Nat} (c : Cut p w d n)
    {source : Env} {body : Expr}
    (h : InitializerCallBody.ClosureAt c.request.state source body c.segment.env
      (.call c.segment.callee c.segment.args))
    (scope : MachineScope.Scoped body) (callee : c.request.callee = .obj h.addr)
    (args : c.request.args = []) :
    Machine.runProgram w d (n+2) p =
      MachineSites.checkpoint (n+2) (c.resume (bodyRun c.request.spare source h.closed body)) := by
  rw [c.program]
  apply congrArg
  simp only [Cut.resume, Segment.resume, M.bind_apply, Request.dispatch, callee, args, dispatch h scope]

/-- Return the result reconstructed by executing the original expression
at the reached candidate call. Refuse a source/candidate mismatch, an
unreached call, or a body that can expose the wrapper frames. -/
def check {prior : InitializerOutput.ReadbackContext} (out : InitializerOutput.Readback prior)
    (n : Nat) : Except String { result : Res World.probe Unit //
      Machine.runProgram World.probe [] (n+2) out.next.installed = result } := do
  let site := out.siteId
  let some unit := (unitsOf out.linked.before.linked).find? (·.id == site) | throw "missing source initializer"
  let .decl .const dest body := unit.stmt | throw "expected a source const initializer"
  let link := out.linked.after
  let some i := (OrderedMachine.active link).findIdx? (·.id == site) | throw "missing candidate initializer"
  let cut ← findCall link n i
  unless cut.segment.id == site && cut.segment.dest == dest do throw "changed initializer destination"
  let some h := InitializerCallBody.ClosureAt.check cut.request.state unit.env body cut.segment.env
      (.call cut.segment.callee cut.segment.args) | throw "helper does not close over the source initializer"
  let some ⟨scope⟩ := MachineScope.check body | throw "initializer can expose its saved frames"
  if callee : cut.request.callee = .obj h.addr then
    if args : cut.request.args = [] then
      return ⟨_, program cut h scope callee args⟩
  throw "wrong dispatch at initializer"

end EsmSplit.Approaches.Operations.InitializerWrapperCut

end
