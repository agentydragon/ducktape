module

public import Operations.Machine.RetainedReply

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink

/-- The same reached machine call, including its continuation, hands out the
same slot and transfers every finite reply through the job checkpoint. -/
theorem matchedReaches_retainedReplies {source candidate : Program} {w : World}
    {d : Display} {n : Nat} {c : MachineSites.Cut w n .lexical}
    {name : String} {a : Addr} {o : Obj}
    (left : MachineSites.Reached source d c) (right : MachineSites.Reached candidate d c)
    (callee : c.callee = .host name) (arg : c.argument = .obj a)
    (route : hostFallback c.atCall name a) (atObj : c.atCall.objAt a = some o) :
    Nonempty (MachineDirectCall.Retained source candidate d c name a o) :=
  ⟨MachineDirectCall.retained ⟨_, left, fun _ => rfl⟩ ⟨_, right, fun _ => rfl⟩ callee arg route atObj⟩

end EsmSplit.Approaches.Operations

end
