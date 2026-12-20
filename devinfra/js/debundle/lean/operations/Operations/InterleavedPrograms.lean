module

public import Operations.Machine.DirectCall
public import EsmSplit.CoreJS.InterleavedCallbacks

@[expose] public section

namespace CoreJS.InterleavedCallbacks

open EsmSplit.Approaches.Operations HoistedFunctionLink LinkedBehavior

/-- The shared lexical cut checks each linked prefix and the continuation for
every reply. After interleaved calls, resume that continuation with the exact
remaining conversation. Only normal completion reaches the job checkpoint. -/
theorem ordered {w : World} {p q : Program} {d : Display} {name : String} {a b : Writer}
    {cell : Addr} {v : Val} {fs : List Writer} (n : Nat)
    {c : MachineSites.Cut w (n + 12 + fs.length) .lexical}
    (source : MachineDirectCall.Reached p d c) (candidate : MachineDirectCall.Reached q d c)
    (callee : c.callee = .host name) (arg : c.argument = .obj a.addr)
    (route : hostFallback c.atCall name a.addr)
    (left : Saved c.atCall cell a) (right : Saved c.atCall cell b)
    (live : c.atCall.cellAt cell = some ⟨some v, true⟩)
    (asked : Requests w a b (.host name (.prim .undef) [.handle a.slot] false) c.atCall.world.state fs) :
    ∃ frames pending t, frames.map Prod.fst = fs ∧
      History a b cell (n + 16 + fs.length) (.host name (.prim .undef) [.handle a.slot] false)
        c.atCall frames pending t ∧
      let fuel := n + 12 + fs.length + 15
      let remaining := c.resume (Machine.converse (n + 16) hostCode [] pending t)
      let result := remaining.bindM (fun _ => Machine.drainJobs fuel fuel)
      Machine.runProgram w d fuel p = result ∧ Machine.runProgram w d fuel q = result := by
  obtain ⟨frames, pending, t, order, history, outcome⟩ := call_residual route left right live asked n
  have run : c.production = Machine.converse (n + 16) hostCode [] pending t := by
    change Machine.call (n + 12 + fs.length + 5) c.callee .undef [c.argument] c.atCall = _
    rw [callee, arg, show n + 12 + fs.length + 5 = n + 16 + fs.length + 1 by omega, outcome]
  refine ⟨frames, pending, t, order, history, ?_⟩
  dsimp only
  rw [MachineCheckpoint.finish, MachineCheckpoint.finish, source.before, candidate.before, run]
  exact ⟨rfl, rfl⟩

end CoreJS.InterleavedCallbacks

end
