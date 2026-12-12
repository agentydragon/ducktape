module

public import EsmSplit.CoreJS.CallbackHandle
public import EsmSplit.CoreJS.HostDispatch
public import EsmSplit.CoreJS.ThrowingRegistration

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World}

/-- Evidence for one host reply, with any finite number of calls back into
the handed object. Each step uses the actual host decision and evaluator.
A callback exception is reported to the host, which can catch or rethrow it.
A failed conversion, refusal or exhausted bound supplies no evidence. -/
inductive RetainedReply (slot : Nat) : Nat → Told → State w → Except Val Val → State w → Prop where
  | done {n msg s raw mid v t}
      (answer : talk msg s = .ok (.done raw) mid) (decoded : fromW raw mid = .ok v t) :
      RetainedReply slot (n + 1) msg s (.ok v) t
  | threw {n msg s raw mid e t}
      (answer : talk msg s = .ok (.throw raw) mid) (decoded : fromW raw mid = .ok e t) :
      RetainedReply slot (n + 1) msg s (.error e) t
  | call {n msg s receiver args entered result next event sent reply t}
      (ask : talk msg s = .ok (.call (.handle slot) receiver args) entered)
      (called : attempt (perform (callFn n) (construct n) hostCode []
        (.call (.handle slot) receiver args)) entered = .ok result next)
      (reported : toldOf result next = .ok event sent)
      (rest : RetainedReply slot n event sent reply t) :
      RetainedReply slot (n + 1) msg s reply t

theorem RetainedReply.converse {slot n : Nat} {msg : Told} {s t : State w} {reply : Except Val Val}
    (steps : RetainedReply slot n msg s reply t) :
    CoreJS.converse n hostCode [] msg s = match (generalizing := false) reply with
      | .ok v => .ok v t
      | .error e => .throw e t := by
  induction steps with
  | done answer decoded =>
    rw [CoreJS.converse]
    simp only [conversationStep, M.bind_apply, answer, decoded]
  | threw answer decoded =>
    rw [CoreJS.converse]
    simp only [conversationStep, M.bind_apply, answer, decoded, throwVal]
  | call ask called reported _ ih =>
    rw [CoreJS.converse]
    unfold construct at called
    simp only [conversationStep, M.bind_apply, ask, called, reported, ih]

/-- A normal reply initializes the result in the state left by reentry and
runs the real suffix. A host throw keeps that state's effects and skips both.
Only completed or throwing suffixes give whole-program outcomes here. -/
theorem OrderedLinks.retainedReplies {source candidate : Program} {display : Display}
    {n : Nat} {site : TerminalCall} {rest : List LinkedUnit} {s : State w} {name : String} {a : Addr} {o : Obj}
    (proof : OrderedLinks source candidate)
    (hit : Reaches source display callFn (n + 2) site.id (site.withRest callFn n rest) s)
    (callee : site.callee = .host name) (arg : site.argument = .obj a)
    (route : hostFallback s name a) (atObj : s.objAt a = some o) :
    ∃ k handed, toW (.obj a) s = .ok (.handle k) handed ∧ CallbackHandle.Holds handed k a o ∧
      let reply := RetainedReply k (n + 1) (.host name (.prim .undef) [.handle k] false) handed
      let both := fun outcome => runProgram w display (n + 4) source = outcome ∧
        runProgram w display (n + 4) candidate = outcome
      (∀ v next, reply (.ok v) next →
        let start := { next.assign site.result v with region := 0 }
        site.pending.resume v next = .ok () start ∧
        (next.cellAt site.result = some ⟨none, false⟩ → start.cellAt site.result = some ⟨some v, false⟩) ∧
        (∀ cell, cell ≠ site.result → start.cellAt cell = next.cellAt cell) ∧
        (∀ t, runUnits (n + 4) rest start = .ok () t → both (.ok () t)) ∧
        (∀ e t, runUnits (n + 4) rest start = .throw e t → both (.throw e t))) ∧
      (∀ e next, reply (.error e) next → both (.throw e next)) := by
  obtain ⟨k, handed, sent, _, before, after⟩ :=
    proof.hostDispatch hit callee (congrArg (fun v => [v]) arg) route
  obtain ⟨_, _, other, held⟩ := CallbackHandle.handoff atObj
  rw [sent] at other
  cases other
  refine ⟨k, handed, sent, held, ?_⟩
  dsimp only
  rw [before, after]
  constructor
  · intro v next reply
    refine ⟨rfl, ?_, State.cellAt_assign_other next site.result v, ?_⟩
    · intro fresh
      change (next.assign site.result v).cellAt site.result = _
      rw [State.cellAt_assign_self, fresh]
      rfl
    simp only [M.bind_apply, reply.converse, TerminalCall.withRest, DirectCallSchedule.run_callFn]
    exact ⟨fun _ h => ⟨h, h⟩, fun _ _ h => ⟨h, h⟩⟩
  · intro e next reply
    simp only [M.bind_apply, reply.converse, and_self]

open RetainedCallback ThrowingRegistration

namespace RetainedReply

/-- Call the reader immediately and acknowledge either value with undefined.
The host keeps the supplied slot. -/
def acknowledge : World :=
  { host with talk := fun
    | .host "register" _ [.handle k] false, _ => (.call (.handle k) (.prim .undef) [], some k)
    | .value (.prim (.bool _)), st => (.done (.prim .undef), st)
    | msg, st => host.talk msg st }

/-- Register the same hoisted closure before or after the owner writes.
Both registrations return undefined. Invoking the saved slot in their
respective successor states distinguishes them. -/
theorem sameReturn (n : Nat) :
    ∃ s : State acknowledge, let t := s.assign ⟨1, 0⟩ (.bool true)
      let reply := fun u => RetainedReply 0 (n + 5) (.host "register" (.prim .undef) [.handle 0] false)
        u (.ok .undef) (withHostState u (some 0))
      register original (initialState acknowledge 2 []) = .ok (.handle 0) s ∧
      writeVar owner "value" (.bool true) s = .ok () t ∧ reply s ∧ reply t ∧
      invoke (n + 4) 0 (withHostState s (some 0)) =
        .ok (.value (.prim (.bool false))) (withHostState s (some 0)) ∧
      invoke (n + 4) 0 (withHostState t (some 0)) =
        .ok (.value (.prim (.bool true))) (withHostState t (some 0)) := by
  have same : SameUnit original original := ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨_, s, sent, _, seen⟩ := ordered_hoist_host acknowledge same
  have deliver {u : State acknowledge} {b : Bool}
      (call : invoke (n + 4) 0 (withHostState u (some 0)) =
        .ok (.value (.prim (.bool b))) (withHostState u (some 0))) :
      RetainedReply 0 (n + 5) (.host "register" (.prim .undef) [.handle 0] false)
        u (.ok .undef) (withHostState u (some 0)) := by
    refine .call (entered := withHostState u (some 0)) (next := withHostState u (some 0))
      (result := .ok (.value (.prim (.bool b)))) (receiver := .prim .undef) (args := [])
      rfl ?_ rfl (.done rfl rfl)
    unfold invoke at call
    simp only [attempt, call]
  have reads := seen (some 0) n
  exact ⟨s, sent, (seen s.world.state n).2.1, deliver reads.1, deliver reads.2.2, reads.1, reads.2.2⟩

end RetainedReply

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
      ∀ m, callSaved (m + 5) t = .ok (.bool false) t ∧ callSaved (m + 5) next = .ok (.bool true) next := by
  have route : hostFallback s "register" a := by
    have objects : worldArgs "register" .undef [.obj a] = none := by
      unfold worldArgs
      cases worldFunction "register" with
      | none => rfl
      | some method => cases method <;> rfl
    have prefixNe : "register".startsWith "get TypedArray.prototype." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    simp only [hostFallback, hostAnswers, objects, prefixNe]
    rfl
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
    simp only [arrayIsArray, M.bind_apply, inspectProxy, State.proxyOf, atObj, Option.bind_some,
      ordinary, Option.map_none, Option.getD_none, get]
    rfl
  simp only [OpenCall.invoke, callee, args, M.bind_apply, native]

end CoreJS.HoistedFunctionLink

end
