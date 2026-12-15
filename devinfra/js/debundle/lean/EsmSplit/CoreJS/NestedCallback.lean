module

public import EsmSplit.CoreJS.CallbackInitialization
public import EsmSplit.CoreJS.VisibleCallback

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

/-- Expose the inner conversation at the exact fuel used by the outer
closure. The equation also holds when the inner conversation fails. -/
theorem call_wrapper {s : State w} (opaqueCall : worldFunction "recall" = none)
    (atObj : s.objAt b = some p) (ordinary : p.proxy = none)
    (code : p.code = some (.closure wrapper closed [])) (n : Nat) :
    callFn (n + 5) (.obj b) .undef [] s = converse n hostCode [] recallMsg s := by
  have get : getNonProxyObj b s = .ok p s := by simp [getNonProxyObj, atObj, ordinary]
  have dispatch : callFn (n + 5) (.obj b) .undef [] s =
      runLocalCall (callFn (n + 4)) (execStmts (n + 4)) wrapper closed .undef [] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, atObj, Option.bind_some, ordinary, get, code]
    rfl
  rw [dispatch]
  let inner := { closed with this := Val.undef }
  have route : callFn (W := w) (n + 1) (.host "recall") .undef [] = converse n hostCode [] recallMsg := by
    funext u
    have prefixNe : "recall".startsWith "get TypedArray.prototype." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    have fallback : hostAnswers u "recall" .undef [] = false := by
      simp only [hostAnswers, prefixNe, worldArgs, opaqueCall]
      rfl
    change (if hostAnswers u "recall" .undef [] then hostCall "recall" .undef []
      else converse n hostCode [] recallMsg) u = _
    rw [fallback]
    rfl
  change (((callFn (n + 1) (.host "recall") .undef [] >>= fun v => pure (Flow.ret v)) >>= fun flow =>
    match flow with
    | .normal => execStmts (n + 3) inner []
    | other => pure other) >>= Flow.functionResult) s = _
  rw [route]
  cases h : converse n hostCode [] recallMsg s <;> simp only [M.bind_apply, h] <;> rfl

variable {propagate : Bool} {s t : State (host propagate)}

private theorem dispatch {name : String} (known : name = "save" ∨ name = "register")
    (hand : toW (.obj a) s = .ok (.handle k) t) (n : Nat) :
    callFn (n + 1) (.host name) .undef [.obj a] s =
      converse n hostCode [] (.host name (.prim .undef) [.handle k] false) t := by
  have prefixNe : name.startsWith "get TypedArray.prototype." = false := by
    rcases known with rfl | rfl <;> exact String.startsWith_string_eq_false_iff.mpr (by decide)
  have objects : worldArgs name .undef [.obj a] = none := by
    unfold worldArgs
    cases worldFunction name with
    | none => rfl
    | some method => cases method <;> rfl
  have fallback : hostAnswers s name .undef [.obj a] = false := by
    simp only [hostAnswers, prefixNe, objects]
    rcases known with rfl | rfl <;> rfl
  have route : callFn (n + 1) (.host name) .undef [.obj a] s =
      (if hostAnswers s name .undef [.obj a] then hostCall name .undef [.obj a]
       else [Val.obj a].mapM toW >>= fun args => converse n hostCode []
         (.host name (.prim .undef) args false)) s := by
    rcases known with rfl | rfl <;> rfl
  rw [route]
  simp only [fallback, Bool.false_eq_true, ↓reduceIte, List.mapM_cons, List.mapM_nil, pure_bind, M.bind_apply, hand]
  rfl

/-- Derive the canonical retained slot from the earlier production call. -/
theorem saved (atObj : s.objAt a = some o)
    (ran : callFn (n + 2) (.host "save") .undef [.obj a] s = .ok .undef t) :
    ∃ k, t.world.state = some k ∧ Holds t k a o := by
  obtain ⟨k, sent, hand, held⟩ := handoff atObj
  have run : callFn (n + 2) (.host "save") .undef [.obj a] s =
      .ok .undef (withHostState sent (some k)) := by
    rw [dispatch (.inl rfl) hand (n + 1)]
    rfl
  rw [run] at ran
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

def Dialogue (slot fuel : Nat) (msg : Told) (s : State (host propagate)) (answer : Answer) : Prop :=
  let out := answer.forward propagate
  Visible slot fuel msg s [(msg, ask slot), (answer.report, out.decision)] ∧
    RetainedReply slot fuel msg s out.reply s

theorem dialogue {msg : Told} {answer : Answer}
    (request : talk msg s = .ok (ask k) s)
    (called : invoke (n + 1) k s = answer.delivered s) :
    Dialogue k (n + 2) msg s answer := by
  unfold invoke at called
  cases answer with
  | value v =>
    have step : attempt (perform (callFn (n + 1)) (construct (n + 1)) hostCode [] (ask k)) s =
        .ok (.ok (.value (.prim v))) s := by simp only [ask, attempt, called, Answer.delivered]
    constructor <;> exact .call request step rfl (.done rfl rfl)
  | early =>
    have step : attempt (perform (callFn (n + 1)) (construct (n + 1)) hostCode [] (ask k)) s =
        .ok (.error (.error .reference CallbackInitialization.message)) s := by
      simp only [ask, attempt, called, Answer.delivered]
    cases propagate
    · constructor <;> exact .call request step rfl (.done rfl rfl)
    · constructor <;> exact .call request step rfl (.threw rfl rfl)

/-- A caught TDZ error and a successful false read give the wrapper
the same answer. The actual inner transcript still distinguishes them. -/
theorem caught {u : State (host false)} (early : Dialogue k n recallMsg u .early) :
    RetainedReply k n recallMsg u (.ok (.bool false)) u ∧
      ¬ Dialogue k n recallMsg u (.value (.bool false)) := by
  refine ⟨early.2, fun normal => ?_⟩
  cases early.1.unique normal.1

/-- Nest the actual inner dialogue inside the wrapper's call. A caught
inner exception becomes a normal outer report. Propagation reports the
same exception twice and leaves both canonical slots intact. -/
theorem nested {answer : Answer} (opaqueCall : worldFunction "recall" = none)
    (remembered : s.world.state = some k)
    (inner : Holds s k a o) (outer : Holds s j b p)
    (ordinary : p.proxy = none) (code : p.code = some (.closure wrapper closed []))
    (read : invoke (n + 4) k s = answer.delivered s) :
    Dialogue k (n + 5) recallMsg s answer ∧
      callFn (n + 10) (.obj b) .undef [] s = converse (n + 5) hostCode [] recallMsg s ∧
      Dialogue j (n + 11) (registerOuter j) s (answer.forward propagate) ∧
      (k = j ↔ a = b) := by
  have request : talk recallMsg s = .ok (ask k) s := by
    rw [talk_apply, remembered]
    change Res.ok (ask k) (withHostState s (some k)) = _
    rw [← remembered]
    rfl
  have inside := dialogue request read
  have body := call_wrapper opaqueCall outer.2 ordinary code (n + 5)
  refine ⟨inside, body, dialogue rfl ?_, inner.sameSlot_iff outer⟩
  change ((fromW (.handle j) >>= fun fn => callFn (n + 10) fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) s) = _
  have actual := inside.2.converse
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
    (ran : callFn (n + 12) (.host "save") .undef [.obj a] s = .ok .undef t)
    (atWrapper : t.objAt b = some p) (plain : p.proxy = none)
    (body : p.code = some (.closure wrapper env []))
    (binding : (atRegistration t result id).cellAt cell = some ⟨value.map Val.bool, true⟩) :
    ∃ k j u, toW (.obj b) (atRegistration t result id) = .ok (.handle j) u ∧
      Holds u k a o ∧ Holds u j b p ∧ (k = j ↔ a = b) ∧
      Dialogue k (n + 5) recallMsg u (observation value) ∧
      callFn (n + 10) (.obj b) .undef [] u = converse (n + 5) hostCode [] recallMsg u ∧
      Dialogue j (n + 11) (registerOuter j) u ((observation value).forward propagate) ∧
      callFn (n + 12) (.host "register") .undef [.obj b] (atRegistration t result id) =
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
  have called : invoke (n + 4) k u = (observation value).delivered u := by
    cases value with
    | none => exact CallbackInitialization.early inner.lookup inner.2 ordinary code capture frame.2 n
    | some v =>
      have read := call_reads (s := u) (v := .bool v) inner.2 ordinary code capture frame.2 n
      change ((fromW (.handle k) >>= fun fn => callFn (n + 4) fn .undef [] >>= fun x =>
        toW x >>= fun out => pure (Told.value out)) u) = _
      simp only [M.bind_apply, inner.resolve, read]
      rfl
  obtain ⟨inside, actual, outside, alias⟩ := nested opaqueCall frame.1 inner outer plain body called
  refine ⟨k, j, u, sent, inner, outer, alias, inside, actual, outside, ?_⟩
  have forward (answer : Answer) : (answer.forward propagate).forward propagate = answer.forward propagate := by
    cases propagate <;> cases answer <;> rfl
  have done := outside.2.converse
  rw [forward] at done
  rw [dispatch (.inr rfl) sent (n + 11)]
  exact done

end CoreJS.NestedCallback

end
