module

public import EsmSplit.CoreJS.HostDispatchClient

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink

/-- Equal units give the same continuation for every returned value and
state, even when the captured environments differ outside the free names.
Both links must reach the same call before the host answers. -/
theorem matchedReaches_retainedReplies {source candidate : Program} {w : World}
    {display : Display} {n : Nat} {site : TerminalCall}
    {sourceRest candidateRest : List LinkedUnit}
    {s : State w} {name : String} {a : Addr} {o : Obj}
    (sourceHit : Reaches source display callFn (n + 2) site.id
      (site.withRest callFn n sourceRest) s)
    (candidateHit : Reaches candidate display callFn (n + 2) site.id
      (site.withRest callFn n candidateRest) s)
    (sameSuffix : SameUnits sourceRest candidateRest)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    RetainedReplyTransfer (source := source) (candidate := candidate)
      display n site sourceRest s name a o := by
  have same : site.withRest (w := w) callFn n sourceRest = site.withRest callFn n candidateRest := by
    simp only [TerminalCall.withRest, DirectCallSchedule.run_same (W := w) callFn (n + 4) sameSuffix]
  rw [← same] at candidateHit
  exact sourceHit.retainedReplies candidateHit callee arg route atObj

end EsmSplit.Approaches.Operations

end
