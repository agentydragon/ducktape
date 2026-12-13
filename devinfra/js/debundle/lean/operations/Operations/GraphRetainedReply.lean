module

public import Operations.Graph
public import EsmSplit.CoreJS.HostDispatchClient

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink

/-- The reply and continuation contract transferred by an ordered graph
operation. `display` is one fixed presentation for the reached call and both
programs; this does not bridge a rename to a different display. -/
abbrev RetainedReplyTransfer {source candidate : Program} {w : World}
    (display : Display) (n : Nat) (site : TerminalCall) (rest : List LinkedUnit)
    (s : State w) (name : String) (a : Addr) (o : Obj) : Prop :=
  ∃ k handed, toW (.obj a) s = .ok (.handle k) handed ∧ CallbackHandle.Holds handed k a o ∧
    let reply := RetainedReply k (n + 1) (.host name (.prim .undef) [.handle k] false) handed
    let both := fun outcome => runProgram w display (n + 4) source = outcome ∧
      runProgram w display (n + 4) candidate = outcome
    (∀ v nextState, reply (.ok v) nextState →
      let start := { nextState.assign site.result v with region := 0 }
      site.pending.resume v nextState = .ok () start ∧
      (nextState.cellAt site.result = some ⟨none, false⟩ → start.cellAt site.result = some ⟨some v, false⟩) ∧
      (∀ cell, cell ≠ site.result → start.cellAt cell = nextState.cellAt cell) ∧
      (∀ t, runUnits (n + 4) rest start = .ok () t → both (.ok () t)) ∧
      (∀ e t, runUnits (n + 4) rest start = .throw e t → both (.throw e t))) ∧
    (∀ e nextState, reply (.error e) nextState → both (.throw e nextState))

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
    RetainedReplyTransfer (source := state.installed) (candidate := next.layout.installed)
      display n site rest s name a o := by
  exact (GraphState.apply_orderedLinks accepted ordered).retainedReplies
    hit callee arg route atObj

/-- Strictly accepted operation sequences compose the same universal retained
reply contract. Only the final ordered evidence is needed; `applyAll_orderedLinks`
composes every accepted intermediate check back to the original installation. -/
theorem GraphState.applyAll_retainedReplies {state next : GraphState} {ops : List Operation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    (display : Display) {w : World} {n : Nat} {site : TerminalCall}
    {rest : List LinkedUnit} {s : State w} {name : String} {a : Addr} {o : Obj}
    (hit : Reaches state.installed display callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    RetainedReplyTransfer (source := state.installed) (candidate := next.layout.installed)
      display n site rest s name a o := by
  exact (GraphState.applyAll_orderedLinks accepted ordered).retainedReplies
    hit callee arg route atObj

/-- Keep-going transfers the same universal reply contract over precisely its
accepted subset. Refused requests contribute no operation to the final layout;
the fixed `display` remains the one used by the reached continuation. -/
theorem GraphState.applyKeepGoing_retainedReplies {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (ordered : (next.layout.proof matches .ordered _) = true)
    (display : Display) {w : World} {n : Nat} {site : TerminalCall}
    {rest : List LinkedUnit} {s : State w} {name : String} {a : Addr} {o : Obj}
    (hit : Reaches state.installed display callFn (n + 2) site.id
      (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    RetainedReplyTransfer (source := state.installed) (candidate := next.layout.installed)
      display n site rest s name a o := by
  exact (GraphState.applyKeepGoing_orderedLinks run ordered).retainedReplies
    hit callee arg route atObj

end EsmSplit.Approaches.Operations

end
