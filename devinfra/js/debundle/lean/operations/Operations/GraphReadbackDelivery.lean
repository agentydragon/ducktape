module

public import Operations.GraphReadbackContinuation

@[expose] public section

namespace EsmSplit.Approaches.Operations.RetainedDelivery

open CoreJS

variable {w : World}

/-- Pin the public bound function's cell and the callback the world
retained at startup. The waiting closure and callback have different captures. -/
structure Target where
  deliver : Addr
  slot : Nat
  callback : Addr
  progress : Addr
  promise : Addr

def requestSlot (bound : BoundFunctions.State) (deliver : Addr) (s : State w) : Option Nat := do
  let .host name ← (s.cellAt deliver).bind Binding.value | none
  let .call (.handle k) (.prim .undef) [.prim (.num 4)] ← BoundFunctions.call? bound name [] | none
  return k

def retained (bound : BoundFunctions.State) (target : Target) (s : State w) : Bool :=
  requestSlot bound target.deliver s == some target.slot &&
    s.world.handed[target.slot]? == some target.callback &&
    validThenHandler target.callback target.progress s target.callback

theorem retained_resolves {bound : BoundFunctions.State} {target : Target} {s : State w}
    (ok : retained bound target s = true) :
    requestSlot bound target.deliver s = some target.slot ∧
      fromW (.handle target.slot) s = .ok (.obj target.callback) s := by
  simp only [retained, Bool.and_eq_true, beq_iff_eq] at ok
  exact ⟨ok.1.1, by simp [fromW, ok.1.2]⟩

def resolve (fuel : Nat) (cap : PromiseCapability) : Except Val Val → M w Val
  | .ok value => callFn fuel cap.resolve .undef [value]
  | .error reason => callFn fuel cap.reject .undef [reason]

/-- Catch only the language throw of the waiting handler. Keep the state
after the nested bound call and before settling the waiting promise. -/
def settle (fuel : Nat) (cap : PromiseCapability) (handler : Addr) (arg : Val) :
    M w (Except Val Val × State w) := do
  let completion ← attempt (callFn fuel (.obj handler) .undef [arg])
  let mid ← getState
  let .undef ← resolve fuel cap completion | unknown "unsupported delivery resolver result"
  pure (completion, mid)

theorem settle_success {fuel : Nat} {cap : PromiseCapability} {handler : Addr} {arg : Val}
    {completion : Except Val Val} {before mid after : State w}
    (ok : settle fuel cap handler arg before = .ok (completion, mid) after) :
    callFn fuel (.obj handler) .undef [arg] before =
      (match completion with | .ok v => .ok v mid | .error v => .throw v mid) ∧
    resolve fuel cap completion mid = .ok .undef after := by
  unfold settle at ok
  cases invoked : attempt (callFn fuel (.obj handler) .undef [arg]) before with
  | ok result state =>
    simp only [M.bind_apply, invoked, getState] at ok
    cases resolved : resolve fuel cap result state with
    | ok v settled =>
      cases v <;> simp [resolved, pure, unknown] at ok
      obtain ⟨⟨rfl, rfl⟩, rfl⟩ := ok
      refine ⟨?_, resolved⟩
      cases ran : callFn fuel (.obj handler) .undef [arg] before <;>
        simp [attempt, ran] at invoked <;> obtain ⟨rfl, rfl⟩ := invoked <;> rfl
    | _ => simp [resolved] at ok
  | _ => simp [M.bind_apply, invoked] at ok

/-- Check the startup handle before dequeuing. The evaluator itself runs
the waiting closure, including the ECMAScript bound-function dispatch. -/
def step (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (bound : State w → BoundFunctions.State) (target : Target) (expected : Job) :
    M w (Except Val Val × State w) := do
  let before ← getState
  unless before.jobs[0]? == some expected do unknown "unexpected FIFO head"
  unless retained (bound before) target before do unknown "unexpected retained callback"
  let (promise, cap, handler, arg) ← takeThenHead valid fun s h =>
    match (s.objAt h).bind Obj.code with
    | some (.closure _ env _) => env.vars.lookup "deliver" == some target.deliver
    | _ => false
  unless promise == target.promise do unknown "wrong waiting promise"
  let (completion, mid) ← settle fuel cap handler arg
  let slot : PromiseSlot := match completion with
    | .ok value => .fulfilled value
    | .error reason => .rejected reason
  unless (← getNonProxyObj promise).promise == some slot do
    unknown "wrong waiting settlement"
  pure (completion, mid)

structure Trace (w : World) where
  completion : Except Val Val
  returned : State w
  settled : State w
  later : List (Val × State w)

def trace (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (bound : State w → BoundFunctions.State) (target : Target) (waiting : Job)
    (capture : State w → Addr → Bool) (tail : List Job) : M w (Trace w) := do
  let (completion, returned) ← step fuel valid bound target waiting
  let settled ← getState
  let later ← ReactionTrace.steps fuel valid capture tail
  pure { completion, returned, settled, later }

/-- Success requires the expected head, its original retained handle, and
both the waiting step and every requested tail job to have finished. -/
theorem trace_success {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {bound : State w → BoundFunctions.State} {target : Target} {waiting : Job}
    {capture : State w → Addr → Bool} {tail : List Job} {before final : State w} {t : Trace w}
    (ok : trace fuel valid bound target waiting capture tail before = .ok t final) :
    before.jobs[0]? = some waiting ∧
    retained (bound before) target before = true ∧
    step fuel valid bound target waiting before = .ok (t.completion, t.returned) t.settled ∧
    ReactionTrace.steps fuel valid capture tail t.settled = .ok t.later final := by
  cases ran : step fuel valid bound target waiting before with
  | ok pair settled =>
    obtain ⟨completion, returned⟩ := pair
    simp only [trace, M.bind_apply, ran, getState] at ok
    cases more : ReactionTrace.steps fuel valid capture tail settled with
    | ok later stop =>
      simp [more, pure] at ok
      obtain ⟨rfl, rfl⟩ := ok
      have head : before.jobs[0]? = some waiting := by
        apply Classical.byContradiction
        intro mismatch
        simp [step, M.bind_apply, getState, mismatch, unknown] at ran
      refine ⟨head, ?_, rfl, more⟩
      cases check : retained (bound before) target before with
      | true => rfl
      | false => simp [step, M.bind_apply, getState, head, check, unknown] at ran
    | _ => simp [more] at ok
  | _ => simp [trace, M.bind_apply, ran] at ok

def resume (next : M w (Trace w)) : Res w (ThenRejection.Observation × State w) → Res w (Trace w)
  | .ok _ state => next state
  | .throw value state => .throw value state
  | .unknown why state => .unknown why state
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- Transport the entire bounded continuation from real installation,
including its intermediate states or any stop before delivery completes. -/
theorem resume_staged_eq {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State w} (valid : State w → Addr → PromiseCapability → Bool)
    (cells : ThenRejection.Cells) (sourceRun : beforeJobs w display fuel source = .ok () final)
    (installation : (actual >>= (LinkedInput.installTemplates · templates)) = .ok installed)
    (readback : StartupTraceReadback installed display fuel module "progress"
      cells.progress final (.ok ()) (readCell cells.progress final))
    (next : M w (Trace w)) :
    (resume next <$> ThenRejection.staged w valid cells display fuel actual templates) =
      .ok (resume next (ThenRejection.run w valid cells display fuel source)) := by
  rw [ThenRejection.staged_eq valid cells sourceRun installation readback]
  rfl

end EsmSplit.Approaches.Operations.RetainedDelivery

end
