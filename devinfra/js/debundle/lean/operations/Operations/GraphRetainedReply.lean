module

public import Operations.Graph
public import EsmSplit.CoreJS.HostDispatchClient

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink

/-- A successful graph operation carrying the ordered tag transfers every
permitted retained host conversation through the reached call and its actual
suffix on the installed candidate. In particular, callback reentry effects
remain in the host state on both normal and throwing replies. -/
theorem GraphState.apply_retainedReplies {state next : GraphState} {op : Operation}
    {existing : List String} {w : World} {display : Display}
    {n : Nat} {site : TerminalCall} {rest : List LinkedUnit} {s : State w}
    {name : String} {a : Addr} {o : Obj}
    (accepted : state.apply op existing = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    (hit : Reaches state.installed display callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    ∃ k handed, toW (.obj a) s = .ok (.handle k) handed ∧ CallbackHandle.Holds handed k a o ∧
      let reply := RetainedReply k (n + 1) (.host name (.prim .undef) [.handle k] false) handed
      let both := fun outcome => runProgram w display (n + 4) state.installed = outcome ∧
        runProgram w display (n + 4) next.layout.installed = outcome
      (∀ v nextState, reply (.ok v) nextState →
        let start := { nextState.assign site.result v with region := 0 }
        site.pending.resume v nextState = .ok () start ∧
        (nextState.cellAt site.result = some ⟨none, false⟩ → start.cellAt site.result = some ⟨some v, false⟩) ∧
        (∀ cell, cell ≠ site.result → start.cellAt cell = nextState.cellAt cell) ∧
        (∀ t, runUnits (n + 4) rest start = .ok () t → both (.ok () t)) ∧
        (∀ e t, runUnits (n + 4) rest start = .throw e t → both (.throw e t))) ∧
      (∀ e nextState, reply (.error e) nextState → both (.throw e nextState)) := by
  exact (GraphState.apply_orderedLinks accepted ordered).retainedReplies
    hit callee arg route atObj

end EsmSplit.Approaches.Operations

end
