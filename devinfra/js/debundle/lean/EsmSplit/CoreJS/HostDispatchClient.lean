module

public import EsmSplit.CoreJS.CallbackHandle
public import EsmSplit.CoreJS.CallbackPrefix
public import EsmSplit.CoreJS.HostDispatch
public import EsmSplit.CoreJS.ThrowingRegistration

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World}

theorem hostFallback_register (s : State w) (a : Addr) : hostFallback s "register" a := by
  have prefixNe : "register".startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  simp only [hostFallback, ExternalCall.eligible, hostAnswers, ExternalCall.worldArgs_object, prefixNe]
  rfl

/-- The ordered graph proofs still use the recursive startup interpreter. -/
abbrev startupRequest (n : Nat) : Request → M w Told :=
  perform (callFn n) (construct n) hostCode []

abbrev RetainedReply := ReplyFor (w := w) startupRequest

theorem RetainedReply.converse {slot n : Nat} {msg : Told} {s t : State w} {reply : Except Val Val}
    (steps : RetainedReply slot n msg s reply t) :
    CoreJS.converse n hostCode [] msg s = match (generalizing := false) reply with
      | .ok v => .ok v t
      | .error e => .throw e t := by
  exact ReplyFor.finish (fun i => CoreJS.converse i hostCode []) (fun _ _ => rfl) steps

/-- The recursive graph clients use one display for the reached call and
both programs. The host may call back into the handed object before it
answers. Only completed or throwing suffixes supply whole-program outcomes. -/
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

/-- Two reached initializers share the actual request, state and continuation.
A normal reply initializes the result after reentry. A host throw keeps
the reentrant effects and skips the initializer and suffix. -/
theorem Reaches.retainedReplies {source candidate : Program} {display : Display}
    {n : Nat} {site : TerminalCall} {rest : List LinkedUnit} {s : State w} {name : String} {a : Addr} {o : Obj}
    (hit : Reaches source display callFn (n + 2) site.id (site.withRest callFn n rest) s)
    (target : Reaches candidate display callFn (n + 2) site.id (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    RetainedReplyTransfer (source := source) (candidate := candidate) display n site rest s name a o := by
  obtain ⟨k, handed, sent, held⟩ := CallbackHandle.handoff atObj
  let c := site.withRest (w := w) callFn n rest
  have before : CoreJS.runProgram w display (n + 4) source =
      (converse (n + 1) hostCode [] (.host name (.prim .undef) [.handle k] false) >>= c.resume) handed := by
    rw [hit.runProgram, OpenCall.invoke_host (c := c) callee (congrArg (fun v => [v]) arg) route (n + 1)]
    simp only [M.bind_apply, sent]
  have after := target.runProgram.trans hit.runProgram.symm
  refine ⟨k, handed, sent, held, ?_⟩
  dsimp only
  rw [after, before]
  constructor
  · intro v next reply
    refine ⟨rfl, ?_, State.cellAt_assign_other next site.result v, ?_⟩
    · intro fresh
      change (next.assign site.result v).cellAt site.result = _
      rw [State.cellAt_assign_self, fresh]
      rfl
    simp only [M.bind_apply, reply.converse, c, TerminalCall.withRest, DirectCallSchedule.run_callFn]
    exact ⟨fun _ h => ⟨h, h⟩, fun _ _ h => ⟨h, h⟩⟩
  · intro e next reply
    simp only [M.bind_apply, reply.converse, and_self]

/-- Ordered links supply the second suspension from the first. -/
theorem OrderedLinks.retainedReplies {source candidate : Program} {display : Display}
    {n : Nat} {site : TerminalCall} {rest : List LinkedUnit} {s : State w} {name : String} {a : Addr} {o : Obj}
    (proof : OrderedLinks source candidate)
    (hit : Reaches source display callFn (n + 2) site.id (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    RetainedReplyTransfer (source := source) (candidate := candidate) display n site rest s name a o :=
  hit.retainedReplies (proof.openCall hit) callee arg route atObj

open RetainedCallback ThrowingRegistration

/-- In this protocol, registration saves the reader and throws before the
initializer writes its result. From the same throw state, the host can recall
the reader before and after the owner writes the captured cell. This assumes
a reached initializer and a live capture, with no browser scheduling claim. -/
theorem OrderedLinks.registerReader {source candidate : Program} {display : Display}
    {n id : Nat} {c : OpenCall host} {s : State host} {a cell : Addr} {o : Obj} {closed writer : Env}
    (proof : OrderedLinks source candidate) (hit : Reaches source display callFn (n + 2) id c s)
    (callee : c.callee = .host "register") (args : c.args = [.obj a])
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell) (target : writer.vars.lookup "value" = some cell)
    (live : s.cellAt cell = some ⟨some (.bool false), true⟩) :
    ∃ (t : State host) (k : Nat), let next := t.assign cell (.bool true)
      runProgram host display (n + 4) source = .throw (.str "registration failed") t ∧
      runProgram host display (n + 4) candidate = .throw (.str "registration failed") t ∧
      t.cells = s.cells ∧ t.world.state = some k ∧ CallbackHandle.Holds t k a o ∧
      writeVar writer "value" (.bool true) t = .ok () next ∧
      ∀ m, callSaved (m + 8) t = .ok (.bool false) t ∧ callSaved (m + 8) next = .ok (.bool true) next := by
  have route : hostFallback s "register" a := hostFallback_register s a
  obtain ⟨k, handed, sent, _, before, after⟩ := proof.hostDispatch hit callee args route
  obtain ⟨_, _, other, held⟩ := CallbackHandle.handoff atObj
  rw [sent] at other
  cases other
  have cells : handed.cells = s.cells := by
    simp only [toW] at sent
    split at sent <;> cases sent <;> rfl
  let t := withHostState handed (some k)
  have ready : t.cellAt cell = some ⟨some (.bool false), true⟩ := by
    change handed.cellAt cell = _
    simpa only [State.cellAt, cells] using live
  have seen := across_write (s := t) (before := .bool false) held.lookup held.2 ordinary code
    capture target ready (.bool true)
  refine ⟨t, k, before, after, cells, rfl, held, (seen 0).2.1, fun m => ?_⟩
  exact ⟨recall_saved rfl (seen m).1, recall_saved rfl (seen m).2.2⟩

/-- A host identity and an object argument alone do not imply a handoff.
Array.isArray resumes the initializer in the original state, without giving
the world a handle to the argument. -/
theorem OpenCall.invoke_isArray {w : World} {c : OpenCall w} {s : State w} {a : Addr} {o : Obj}
    (callee : c.callee = .host Array.isArrayHandle) (args : c.args = [.obj a])
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none) (n : Nat) :
    hostFallback s Array.isArrayHandle a = false ∧ c.invoke (callFn (n + 1)) s = c.resume (.bool o.array) s := by
  refine ⟨rfl, ?_⟩
  have native : callFn (n + 1) (.host Array.isArrayHandle) .undef [.obj a] s = .ok (.bool o.array) s := by
    change arrayIsArray (.obj a) s = _
    have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, atObj, ordinary]
    simp only [arrayIsArray, arrayBrand, M.bind_apply, inspectProxy, State.proxyOf, atObj,
      Option.bind_some, ordinary, get]
    rfl
  simp only [OpenCall.invoke, callee, args, M.bind_apply, native]

variable {k n m : Nat} {msg pending : Told} {s t : State w} {events : List (Told × Request)}

/-- Match the actual list at the reached call for every completed retained
reply. Both schedules reach the same handoff, and the list is unique there.
No completion of the initializer's continuation is needed. -/
theorem OrderedLinks.visibleCallback {source candidate : Program} {display : Display}
    {id : Nat} {c : OpenCall w} {name : String} {a : Addr} {o : Obj}
    (links : OrderedLinks source candidate)
    (hit : Reaches source display callFn (n + 1) id c s)
    (callee : c.callee = .host name) (args : c.args = [.obj a])
    (route : hostFallback s name a) (allocated : s.objAt a = some o) :
    Reaches candidate display callFn (n + 1) id c s ∧
    ∃ slot handed, toW (.obj a) s = .ok (.handle slot) handed ∧ CallbackHandle.Holds handed slot a o ∧
      let initial := Told.host name (.prim .undef) [.handle slot] false
      ∀ answer final, RetainedReply slot n initial handed answer final →
        ∃ events, VisibleFor startupRequest slot n initial handed events ∧
          (∀ other, VisibleFor startupRequest slot n initial handed other → events = other) ∧
          let outcome := match answer with
            | .ok v => c.resume v final
            | .error e => .throw e final
          runProgram w display (n + 3) source = outcome ∧ runProgram w display (n + 3) candidate = outcome := by
  obtain ⟨slot, handed, sent, _, before, after⟩ := links.hostDispatch hit callee args route
  obtain ⟨_, _, same, held⟩ := CallbackHandle.handoff allocated
  rw [sent] at same
  cases same
  refine ⟨links.openCall hit, slot, handed, sent, held, ?_⟩
  intro initial answer final steps
  obtain ⟨events, seen⟩ := steps.visible
  refine ⟨events, seen, fun _ => seen.unique, ?_⟩
  rw [before, after, M.bind_apply, steps.converse]
  cases answer <;> exact ⟨rfl, rfl⟩

/-- A finite prefix takes both ordered schedules to the same outgoing
message, state and continuation. The residual conversation is still open. -/
theorem OrderedLinks.callbackPrefix {source candidate : Program} {display : Display} {id : Nat}
    {c : OpenCall w} {name : String} {a : Addr} {handed : State w}
    (links : OrderedLinks source candidate) (hit : Reaches source display callFn (n + 1) id c s)
    (callee : c.callee = .host name) (args : c.args = [.obj a]) (route : hostFallback s name a)
    (sent : toW (.obj a) s = .ok (.handle k) handed)
    (steps : CallbackPrefixFor startupRequest k n (.host name (.prim .undef) [.handle k] false) handed events m pending t) :
    Reaches candidate display callFn (n + 1) id c s ∧
      let remaining := (converse m hostCode [] pending >>= c.resume) t
      runProgram w display (n + 3) source = remaining ∧ runProgram w display (n + 3) candidate = remaining := by
  obtain ⟨_, _, actual, _, before, after⟩ := links.hostDispatch hit callee args route
  rw [sent] at actual
  cases actual
  refine ⟨links.openCall hit, ?_⟩
  have residual := steps.remaining (fun i => converse i hostCode []) (fun _ _ => rfl)
  simp only [before, after, M.bind_apply, residual, and_self]

end CoreJS.HoistedFunctionLink

end
