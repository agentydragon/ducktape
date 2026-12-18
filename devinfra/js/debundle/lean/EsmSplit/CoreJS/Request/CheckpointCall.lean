module

public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.Request.Call
public import EsmSplit.CoreJS.Request.ConversationFrame

@[expose] public section

namespace CoreJS

/-- Report the nested operation's value or caught throw exactly as in a host conversation. -/
def reportedCall (call : Call W) (construct : Val → List Val → M W Val) (code : Nat)
    (cells : List (Option Addr)) (f receiver : WVal) (args : List WVal) : M W Told :=
  attempt (perform call construct code cells (.call f receiver args)) >>= toldOf

/-- The reached report supplies the two states; the call frame supplies both
prefix laws. Checking the new payloads does not execute the handler again. -/
def CheckpointRoots.checkCall (allow : HeapNode → Bool) {s t : State W} {cells r R G}
    {call : Call W} {construct code f receiver args msg}
    (frame : CallFramed G r R cells (fun n => allow n) call)
    (access : Access cells (fun n => allow n) s) (active : Runs G r s.region)
    (roots : CheckpointRoots (fun n => allow n) s)
    (ran : reportedCall call construct code cells f receiver args s = .ok msg t) :
    Except String (PLift (CheckpointRoots (fun n => allow n) t)) := by
  have op : ReachFrame G r R cells (fun n => allow n) (fun _ => True)
      (reportedCall call construct code cells f receiver args) :=
    (perform_call call construct code frame f receiver args).request fun result safe =>
      reachFrame_toldOf r R cells _ result (by cases result <;> exact safe)
  have kept := op.preserves s access active
  change (reportedCall call construct code cells f receiver args s).Preserves r R s at kept
  rw [ran] at kept
  exact roots.checkExtension allow kept.jobs kept.errors

end CoreJS
end
