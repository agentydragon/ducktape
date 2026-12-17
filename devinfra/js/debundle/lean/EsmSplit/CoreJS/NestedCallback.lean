module

public import EsmSplit.CoreJS.CallbackHandle
public import EsmSplit.CoreJS.CallbackReader
public import EsmSplit.CoreJS.ExternalCall

@[expose] public section

namespace CoreJS.NestedCallback

open CallbackHandle HoistedFunctionLink RetainedCallback

def wrapper : Func :=
  .mk (.fixed "outer") .normal false [] [.ret (.call (.host "recall") [])]

def ask (k : Nat) := Request.call (.handle k) (.prim .undef) []

def recallMsg := Told.host "recall" (.prim .undef) [] false

def registerOuter (j : Nat) := Told.host "register" (.prim .undef) [.handle j] false

/-- Only save supplies the reader. Reentry from the wrapper passes no arguments. -/
def host (propagate : Bool) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "save" _ [.handle k] false, _ => (.done (.prim .undef), some k)
    | .host "register" _ [.handle j] false, st => (ask j, st)
    | .host "recall" _ [] false, some k => (ask k, some k)
    | .value v, st => (.done v, st)
    | .threw e, st => (if propagate then .throw e else .done (.prim (.bool false)), st)
    | _, st => (.unknown "unexpected nested callback step", st)

variable {w : World} {a b cell : Addr} {o p : Obj} {closed : Env} {k j n : Nat}

open Machine in
/-- Both returning a value and unwinding a throw cross the same two
frames. The final tick observes the result with an empty stack. -/
private theorem returning (m : M w Val) (env : Env) (n : Nat) (s : State w) :
    (((Next.over [.retStmt, .stmtsRest env []] <$> guarded (do give (.val (← m)))) >>=
      Machine.run (n + 3) >>= Ret.flow?) >>= Flow.functionResult) s = m s := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

open Machine in
private theorem call_reader {s : State w} (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed [])) (n : Nat) :
    Machine.call (n + 7) (.obj a) .undef [] s = readVar closed "value" s := by
  simp only [Machine.call, Machine.dispatch, continuation?, getState, atObj, Option.bind_some, code,
    dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, ordinary,
    M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
  let inner := { closed with this := Val.undef }
  exact returning (readVar inner "value") inner n s

open Machine in
/-- Enter the wrapper, evaluate the empty argument list and enter the host.
The call has three ticks left for its return frames even at the smallest bound. -/
theorem call_wrapper {s : State w} (opaqueCall : worldFunction "recall" = none)
    (atObj : s.objAt b = some p) (ordinary : p.proxy = none)
    (code : p.code = some (.closure wrapper closed [])) (n : Nat) :
    Machine.call (n + 11) (.obj b) .undef [] s = Machine.converse (n + 2) hostCode [] recallMsg s := by
  have prefixNe : "recall".startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have fallback : ExternalCall.eligible s "recall" .undef [] := by
    simp only [ExternalCall.eligible, hostAnswers, prefixNe, worldArgs, opaqueCall]
    rfl
  refine Eq.trans ?_ (ExternalCall.machine fallback (n + 2))
  simp only [Machine.call, Machine.dispatch, continuation?, getState, atObj, Option.bind_some, code,
    dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, ordinary,
    M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
  exact returning (Machine.call (n + 3) (.host "recall") .undef []) { closed with this := .undef } n s

variable {propagate : Bool} {s t : State (host propagate)}

private theorem dispatch {name : String} (known : name = "save" ∨ name = "register")
    (hand : toW (.obj a) s = .ok (.handle k) t) (n : Nat) :
    Machine.call (n + 1) (.host name) .undef [.obj a] s =
      Machine.converse n hostCode [] (.host name (.prim .undef) [.handle k] false) t := by
  suffices route : ExternalCall.eligible s name .undef [.obj a] by
    rw [ExternalCall.machine route]
    simp only [show (toW .undef : M (host propagate) WVal) = pure (.prim .undef) from rfl,
      List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
    erw [M.bind_apply, hand]
    rfl
  have prefixNe : name.startsWith "get TypedArray.prototype." = false := by
    rcases known with rfl | rfl <;> exact String.startsWith_string_eq_false_iff.mpr (by decide)
  simp only [ExternalCall.eligible, hostAnswers, prefixNe, ExternalCall.worldArgs_object]
  rcases known with rfl | rfl <;> rfl

/-- Derive the canonical retained slot from the earlier production call. -/
theorem saved (atObj : s.objAt a = some o)
    (ran : Machine.call (n + 2) (.host "save") .undef [.obj a] s = .ok .undef t) :
    ∃ k, t.world.state = some k ∧ Holds t k a o := by
  obtain ⟨k, sent, hand, held⟩ := handoff atObj
  rw [dispatch (.inl rfl) hand (n + 1)] at ran
  change Res.ok Val.undef { sent with world := { sent.world with state := some k } } = _ at ran
  cases ran
  exact ⟨k, rfl, held⟩

/-- The only abrupt answer in this protocol is the reader's actual TDZ error. -/
inductive Answer where
  | value (v : Primitive)
  | early

def Answer.report : Answer → Told
  | .value v => .value (.prim v)
  | .early => .threw (.error .reference CallbackInitialization.message)

def Answer.delivered (s : State w) : Answer → Res w Told
  | .value v => .ok (.value (.prim v)) s
  | .early => .throw (.error .reference CallbackInitialization.message) s

def Answer.forward (propagate : Bool) : Answer → Answer
  | .value v => .value v
  | .early => if propagate then .early else .value (.bool false)

def Answer.decision : Answer → Request
  | .value v => .done (.prim v)
  | .early => .throw (.error .reference CallbackInitialization.message)

def Answer.reply : Answer → Except Val Val
  | .value v => .ok v.val
  | .early => .error (.error .reference CallbackInitialization.message)

def invoke (fuel slot : Nat) : M w Told :=
  perform (Machine.call fuel) (fun f => Machine.construct fuel f f) hostCode [] (ask slot)

/-- This host always makes exactly one call and then ends the conversation.
Keep the actual report to the host, even when it catches the exception. -/
structure Dialogue (slot fuel : Nat) (msg : Told) (s : State (host propagate)) (answer : Answer) : Prop where
  request : talk msg s = .ok (ask slot) s
  called : invoke (fuel - 1) slot s = answer.delivered s
  reported : (attempt (invoke (fuel - 1) slot) >>= toldOf) s = .ok answer.report s
  decision : talk answer.report s = .ok (answer.forward propagate).decision s
  converse : Machine.converse fuel hostCode [] msg s =
    match (generalizing := false) (answer.forward propagate).reply with
    | .ok v => .ok v s
    | .error e => .throw e s

theorem dialogue {msg : Told} {answer : Answer}
    (request : talk msg s = .ok (ask k) s)
    (called : invoke (n + 1) k s = answer.delivered s) :
    Dialogue k (n + 2) msg s answer := by
  have report : (attempt (invoke (n + 1) k) >>= toldOf) s = .ok answer.report s := by
    rw [M.attempt_bind_apply, called]
    cases answer <;> rfl
  refine ⟨request, called, report, ?_, ?_⟩
  · cases answer <;> cases propagate <;> rfl
  rw [Machine.converse]
  simp only [conversationStep, M.bind_apply, request]
  change ((attempt (invoke (n + 1) k) >>= fun result =>
    toldOf result >>= Machine.converse (n + 1) hostCode []) s) = _
  rw [← bind_assoc, M.bind_apply, report]
  cases answer <;> cases propagate <;> rfl

/-- A caught TDZ error and a successful false read give the wrapper
the same answer. The actual inner transcript still distinguishes them. -/
theorem caught {u : State (host false)} (early : Dialogue k n recallMsg u .early) :
    Machine.converse n hostCode [] recallMsg u = .ok (.bool false) u ∧
      ¬ Dialogue k n recallMsg u (.value (.bool false)) := by
  refine ⟨early.converse, fun normal => ?_⟩
  have eq := early.reported.symm.trans normal.reported
  cases eq

/-- Nest the actual inner dialogue inside the wrapper's call. A caught
inner exception becomes a normal outer report. Propagation reports the
same exception twice and leaves both canonical slots intact. -/
theorem nested {answer : Answer} (opaqueCall : worldFunction "recall" = none)
    (remembered : s.world.state = some k)
    (inner : Holds s k a o) (outer : Holds s j b p)
    (ordinary : p.proxy = none) (code : p.code = some (.closure wrapper closed []))
    (read : invoke (n + 7) k s = answer.delivered s) :
    Dialogue k (n + 8) recallMsg s answer ∧
      Machine.call (n + 17) (.obj b) .undef [] s = Machine.converse (n + 8) hostCode [] recallMsg s ∧
      Dialogue j (n + 18) (registerOuter j) s (answer.forward propagate) ∧
      (k = j ↔ a = b) := by
  have request : talk recallMsg s = .ok (ask k) s := by
    rw [talk_apply, remembered]
    change Res.ok (ask k) { s with world := { s.world with state := some k } } = _
    rw [← remembered]
    rfl
  have inside := dialogue request read
  have body := call_wrapper opaqueCall outer.2 ordinary code (n + 6)
  refine ⟨inside, body, dialogue rfl ?_, inner.sameSlot_iff outer⟩
  change ((fromW (.handle j) >>= fun fn => Machine.call (n + 17) fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) s) = _
  have actual := inside.converse
  simp only [M.bind_apply, outer.resolve, body, actual]
  cases answer.forward propagate with
  | value v => cases v <;> rfl
  | early => rfl

def observation : Option Bool → Answer
  | none => .early
  | some v => .value (.bool v)

/-- Finish the save initializer and enter the next direct registration. -/
def atRegistration (t : State w) (result : Addr) (id : Nat) : State w :=
  { t.assign result .undef with region := id + 1 }

/-- Start before save. The reader's slot comes from that call and the
wrapper's from the next handoff. Neither canonical lookup nor the outcome
of either callback is a premise. -/
theorem registration {env : Env} {value : Option Bool} {result : Addr} {id : Nat}
    (opaqueCall : worldFunction "recall" = none)
    (atReader : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure reader closed []))
    (capture : closed.vars.lookup "value" = some cell)
    (ran : Machine.call (n + 19) (.host "save") .undef [.obj a] s = .ok .undef t)
    (atWrapper : t.objAt b = some p) (plain : p.proxy = none)
    (body : p.code = some (.closure wrapper env []))
    (binding : (atRegistration t result id).cellAt cell = some ⟨value.map Val.bool, true⟩) :
    ∃ k j u, toW (.obj b) (atRegistration t result id) = .ok (.handle j) u ∧
      Holds u k a o ∧ Holds u j b p ∧ (k = j ↔ a = b) ∧
      Dialogue k (n + 8) recallMsg u (observation value) ∧
      Machine.call (n + 17) (.obj b) .undef [] u = Machine.converse (n + 8) hostCode [] recallMsg u ∧
      Dialogue j (n + 18) (registerOuter j) u ((observation value).forward propagate) ∧
      Machine.call (n + 19) (.host "register") .undef [.obj b] (atRegistration t result id) =
        match ((observation value).forward propagate).reply with
        | .ok v => .ok v u
        | .error e => .throw e u := by
  obtain ⟨k, remembered, held⟩ := saved atReader ran
  let start := atRegistration t result id
  obtain ⟨j, u, sent, outer⟩ := handoff (s := start) atWrapper
  have inner := Holds.after_handoff (s := start) held sent
  have frame : u.world.state = some k ∧ u.cellAt cell = some ⟨value.map Val.bool, true⟩ := by
    simp only [toW] at sent
    split at sent <;> cases sent <;> exact ⟨remembered, binding⟩
  have called : invoke (n + 7) k u = (observation value).delivered u := by
    change ((fromW (.handle k) >>= fun fn => Machine.call (n + 7) fn .undef [] >>= fun x =>
      toW x >>= fun out => pure (Told.value out)) u) = _
    simp only [M.bind_apply, inner.resolve, call_reader inner.2 ordinary code, readVar, capture,
      getState, frame.2]
    cases value <;> rfl
  obtain ⟨inside, actual, outside, alias⟩ := nested opaqueCall frame.1 inner outer plain body called
  refine ⟨k, j, u, sent, inner, outer, alias, inside, actual, outside, ?_⟩
  have forward (answer : Answer) : (answer.forward propagate).forward propagate = answer.forward propagate := by
    cases propagate <;> cases answer <;> rfl
  have done := outside.converse
  rw [forward] at done
  rw [dispatch (.inr rfl) sent (n + 18)]
  exact done

end CoreJS.NestedCallback

end
