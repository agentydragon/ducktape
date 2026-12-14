module

public import Operations.GraphRetainedReply

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink

/-- Replies to two reached calls with suffixes that agree on each statement
have equal evaluator outcomes, even when their captured environments are not
represented by the same list value. -/
abbrev MatchedRetainedReplyTransfer {source candidate : Program} {w : World}
    (display : Display) (n : Nat) (s : State w) (name : String) (a : Addr) (o : Obj) : Prop :=
  ∃ k handed, toW (.obj a) s = .ok (.handle k) handed ∧ CallbackHandle.Holds handed k a o ∧
    let reply := RetainedReply k (n + 1) (.host name (.prim .undef) [.handle k] false) handed
    (∀ v nextState, reply (.ok v) nextState →
      runProgram w display (n + 4) source = runProgram w display (n + 4) candidate) ∧
    (∀ e nextState, reply (.error e) nextState →
      runProgram w display (n + 4) source = runProgram w display (n + 4) candidate)

/-- If both actual links reach the same initializer request from the same state,
the retained host protocol transfers across suffixes whose scopes agree. The
request correspondence is an explicit pair of reachability witnesses;
whole-program outcome equality alone is not a premise. -/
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
    MatchedRetainedReplyTransfer (source := source) (candidate := candidate) display n s name a o := by
  obtain ⟨k, handed, sent, held⟩ := CallbackHandle.handoff atObj
  let sourceContinuation : OpenCall w := site.withRest (w := w) callFn n sourceRest
  let candidateContinuation : OpenCall w := site.withRest (w := w) callFn n candidateRest
  have args : sourceContinuation.args = [.obj a] :=
    congrArg (fun value => [value]) arg
  have candidateArgs : candidateContinuation.args = [.obj a] :=
    congrArg (fun value => [value]) arg
  have resumeSame (v : Val) : sourceContinuation.resume v = candidateContinuation.resume v := by
    dsimp only [sourceContinuation, candidateContinuation, TerminalCall.withRest]
    apply M.bind_congr_ok
    intro state _ next _
    rw [DirectCallSchedule.run_callFn, DirectCallSchedule.run_callFn]
    exact congrFun (runUnits_same (n + 4) sameSuffix) next
  have sourceConversation : runProgram w display (n + 4) source =
      (converse (n + 1) hostCode [] (.host name (.prim .undef) [.handle k] false) >>=
        sourceContinuation.resume) handed := by
    rw [sourceHit.runProgram, OpenCall.invoke_host (c := sourceContinuation) callee args route (n + 1)]
    simp only [M.bind_apply, sent]
  have candidateConversation : runProgram w display (n + 4) candidate =
      (converse (n + 1) hostCode [] (.host name (.prim .undef) [.handle k] false) >>=
        candidateContinuation.resume) handed := by
    rw [candidateHit.runProgram,
      OpenCall.invoke_host (c := candidateContinuation) callee candidateArgs route (n + 1)]
    simp only [M.bind_apply, sent]
  refine ⟨k, handed, sent, held, ?_, ?_⟩
  · intro v next reply
    rw [sourceConversation, candidateConversation]
    simp only [M.bind_apply, reply.converse]
    exact congrFun (resumeSame v) next
  · intro e next reply
    rw [sourceConversation, candidateConversation]
    simp only [M.bind_apply, reply.converse]

end EsmSplit.Approaches.Operations

end
