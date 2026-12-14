module

public import Operations.GraphRetainedReply

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink

/-- The deterministic `toW` result, with its retained-slot invariant carried
alongside the executable slot and state for fixture use. -/
def handoffWitness {w : World} {s : State w} {a : Addr} {o : Obj}
    (atObj : s.objAt a = some o) :
    Σ k : Nat, Σ handed : State w,
      PLift (toW (.obj a) s = .ok (.handle k) handed ∧ CallbackHandle.Holds handed k a o) := by
  simp only [toW]
  split
  · rename_i k found
    exact ⟨k, s, ⟨rfl, found, atObj⟩⟩
  · rename_i fresh
    refine ⟨s.world.handed.size, _, ⟨rfl, ?_⟩⟩
    refine ⟨?_, atObj⟩
    simp [Array.findIdx?_push, fresh, Option.or]

/-- Replies to two reached calls with suffixes that agree on each statement
have equal evaluator outcomes, even when their captured environments are not
represented by the same list value. -/
structure MatchedRetainedReplyTransfer {source candidate : Program} {w : World}
    (display : Display) (n : Nat) (site : TerminalCall) (rest : List LinkedUnit)
    (s : State w) (name : String) (a : Addr) (o : Obj) where
  slot : Nat
  handed : State w
  sent : toW (.obj a) s = .ok (.handle slot) handed
  held : CallbackHandle.Holds handed slot a o
  normal : ∀ v nextState,
    RetainedReply slot (n + 1) (.host name (.prim .undef) [.handle slot] false) handed
        (.ok v) nextState →
      let start := { nextState.assign site.result v with region := 0 }
      site.pending.resume v nextState = .ok () start ∧
      (nextState.cellAt site.result = some ⟨none, false⟩ → start.cellAt site.result = some ⟨some v, false⟩) ∧
      (∀ cell, cell ≠ site.result → start.cellAt cell = nextState.cellAt cell) ∧
      (∀ t, runUnits (n + 4) rest start = .ok () t →
        runProgram w display (n + 4) source = .ok () t ∧
        runProgram w display (n + 4) candidate = .ok () t) ∧
      (∀ e t, runUnits (n + 4) rest start = .throw e t →
        runProgram w display (n + 4) source = .throw e t ∧
        runProgram w display (n + 4) candidate = .throw e t)
  thrown : ∀ e nextState,
    RetainedReply slot (n + 1) (.host name (.prim .undef) [.handle slot] false) handed
        (.error e) nextState →
      runProgram w display (n + 4) source = .throw e nextState ∧
      runProgram w display (n + 4) candidate = .throw e nextState

theorem MatchedRetainedReplyTransfer.toRetainedReplyTransfer
    {source candidate : Program} {w : World} {display : Display} {n : Nat}
    {site : TerminalCall} {rest : List LinkedUnit} {s : State w} {name : String}
    {a : Addr} {o : Obj} (transfer : MatchedRetainedReplyTransfer
      (source := source) (candidate := candidate) display n site rest s name a o) :
    RetainedReplyTransfer (source := source) (candidate := candidate)
      display n site rest s name a o := by
  exact ⟨transfer.slot, transfer.handed, transfer.sent, transfer.held,
    transfer.normal, transfer.thrown⟩

/-- Executable witnesses for the retained handle and its transfer contract
when both actual links reach the same initializer request from the same state. -/
def matchedReaches_retainedReplyData {source candidate : Program} {w : World}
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
    MatchedRetainedReplyTransfer (source := source) (candidate := candidate)
      display n site sourceRest s name a o := by
  let ⟨k, handed, ⟨sent, held⟩⟩ := handoffWitness atObj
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
    let start : State w := { next.assign site.result v with region := 0 }
    have resumed : site.pending.resume v next = .ok () start := by
      exact rfl
    have completeSource (t : State w) (outcome : Res w Unit)
        (ran : runUnits (n + 4) sourceRest start = outcome) :
        sourceContinuation.resume v next = outcome := by
      simp only [sourceContinuation, TerminalCall.withRest, M.bind_apply,
        resumed, DirectCallSchedule.run_callFn]
      exact ran
    have completeCandidate (t : State w) (outcome : Res w Unit)
        (ran : runUnits (n + 4) sourceRest start = outcome) :
        candidateContinuation.resume v next = outcome := by
      rw [← congrFun (resumeSame v) next]
      exact completeSource t outcome ran
    refine ⟨resumed, ?_, ?_, ?_, ?_⟩
    · intro fresh
      change (next.assign site.result v).cellAt site.result = _
      rw [State.cellAt_assign_self, fresh]
      rfl
    · exact State.cellAt_assign_other next site.result v
    · intro t ran
      have sourceDone := completeSource t (.ok () t) ran
      have candidateDone := completeCandidate t (.ok () t) ran
      rw [sourceConversation, candidateConversation]
      simp only [M.bind_apply, reply.converse, sourceDone, candidateDone]
      exact ⟨trivial, trivial⟩
    · intro e t ran
      have sourceThrow := completeSource t (.throw e t) ran
      have candidateThrow := completeCandidate t (.throw e t) ran
      rw [sourceConversation, candidateConversation]
      simp only [M.bind_apply, reply.converse, sourceThrow, candidateThrow]
      exact ⟨trivial, trivial⟩
  · intro e next reply
    rw [sourceConversation, candidateConversation]
    simp only [M.bind_apply, reply.converse]
    exact ⟨trivial, trivial⟩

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
    RetainedReplyTransfer (source := source) (candidate := candidate)
      display n site sourceRest s name a o := by
  exact (matchedReaches_retainedReplyData sourceHit candidateHit sameSuffix
    callee arg route atObj).toRetainedReplyTransfer

end EsmSplit.Approaches.Operations

end
