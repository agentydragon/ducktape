module

public import Operations.GraphReadbackRejection
import EsmSplit.CoreJS.Frame

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReactionTrace

open CoreJS

variable {w : World}

/-- Accept only a normal handler return with an undefined resolver result. -/
def resolveReturn (fuel : Nat) (kind : ReactionType) (cap : PromiseCapability)
    (handler : Addr) (arg : Val) : M w Val := do
  let job := Job.reaction kind (some cap) (some (.obj handler)) arg
  let (completion, _) ← observeReaction fuel job "unsupported then resolve result"
  let .ok value := completion | unknown "expected a normal reaction return"
  pure value

theorem resolveReturn_success {fuel : Nat} {kind : ReactionType} {cap : PromiseCapability}
    {handler : Addr} {arg value : Val} {before after : State w}
    (ok : resolveReturn fuel kind cap handler arg before = .ok value after) :
    ∃ later returned, before.jobs.toList = .reaction kind (some cap) (some (.obj handler)) arg :: later ∧
      Machine.call true fuel (.obj handler) .undef [arg] { before with jobs := later.toArray } =
        .ok value returned ∧
      Machine.call true fuel cap.resolve .undef [value] returned = .ok .undef after := by
  unfold resolveReturn at ok
  obtain ⟨⟨completion, returned⟩, settled, ran, done⟩ := bind_ok ok
  cases completion <;> simp [pure, unknown] at done
  obtain ⟨rfl, rfl⟩ := done
  obtain ⟨later, fifo, calls⟩ := observeReaction_calls ran
  exact ⟨later, returned, fifo, calls⟩

/-- The expected record is only a check. The actual FIFO supplies
the handler, argument and capability to the two calls. -/
def step (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (capture : State w → Addr → Bool) (expected : Job) : M w Val := do
  unless (← getState).jobs[0]? == some expected do unknown "unexpected FIFO head"
  let .reaction kind .. := expected | unknown "expected an ordinary reaction"
  let (promise, cap, handler, arg) ← checkReactionHead kind valid capture
  let value ← resolveReturn fuel kind cap handler arg
  unless (← getNonProxyObj promise).promise == some (.fulfilled value) do
    unknown "the reaction did not fulfill its own capability with the returned value"
  pure value

/-- The resolver belongs to the checked FIFO head. Its call
starts in the handler's actual return state and produces the recorded state. -/
theorem step_resolver {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {capture : State w → Addr → Bool} {kind : ReactionType} {capability : Option PromiseCapability}
    {callback : Option Val} {argument value : Val} {before after : State w}
    (ok : step fuel valid capture (.reaction kind capability callback argument) before = .ok value after) :
    ∃ promise cap handler arg later returned,
      checkReactionHead kind valid capture before = .ok (promise, cap, handler, arg) before ∧
      before.jobs.toList = .reaction kind (some cap) (some (.obj handler)) arg :: later ∧
      Machine.call true fuel (.obj handler) .undef [arg] { before with jobs := later.toArray } =
        .ok value returned ∧
      Machine.call true fuel cap.resolve .undef [value] returned = .ok .undef after := by
  by_cases head : before.jobs[0]? = some (.reaction kind capability callback argument)
  · cases taken : checkReactionHead kind valid capture before with
    | ok record ready =>
      obtain ⟨promise, cap, handler, arg⟩ := record
      simp [step, M.bind_apply, getState, head, taken, pure] at ok
      cases resolved : resolveReturn fuel kind cap handler arg ready with
      | ok result settled =>
        cases read : getNonProxyObj promise settled with
        | ok obj last =>
          obtain ⟨_, _, rfl⟩ := getNonProxyObj_ok read
          by_cases slot : obj.promise = some (.fulfilled result)
          · simp [resolved, read, slot] at ok
            obtain ⟨rfl, rfl⟩ := ok
            obtain rfl := checkReactionHead_same taken
            obtain ⟨later, returned, fifo, invoked, finished⟩ := resolveReturn_success resolved
            exact ⟨promise, cap, handler, arg, later, returned, rfl, fifo, invoked, finished⟩
          · simp [resolved, read, slot] at ok
            cases ok
        | _ => simp [resolved, read] at ok
      | _ => simp [resolved] at ok
    | _ => simp [step, M.bind_apply, getState, head, taken, pure] at ok
  · simp [step, M.bind_apply, getState, head, unknown] at ok

/-- A finite list of expected heads bounds the continuation. Record the
full post-state after each step without assuming the queue ends there. -/
def steps (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (capture : State w → Addr → Bool) : List Job → M w (List (Val × State w))
  | [] => pure []
  | job :: rest => do
    let value ← step fuel valid capture job
    let state ← getState
    let later ← steps fuel valid capture rest
    pure ((value, state) :: later)

/-- Each recorded intermediate state comes from stepping the actual FIFO
head. In particular, a successful prefix cannot hide a stopped tail. -/
theorem steps_cons_success {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {capture : State w → Addr → Bool} {job : Job} {rest : List Job} {value : Val}
    {before mid after : State w} {later : List (Val × State w)}
    (ok : steps fuel valid capture (job :: rest) before = .ok ((value, mid) :: later) after) :
    before.jobs[0]? = some job ∧ step fuel valid capture job before = .ok value mid ∧
      steps fuel valid capture rest mid = .ok later after := by
  rw [steps] at ok
  obtain ⟨v, s, ran, tail⟩ := bind_ok ok
  simp only [M.bind_apply, getState] at tail
  cases more : steps fuel valid capture rest s with
  | ok vs stop =>
    simp [more, pure] at tail
    obtain ⟨⟨⟨rfl, rfl⟩, rfl⟩, rfl⟩ := tail
    refine ⟨?_, ran, more⟩
    apply Classical.byContradiction
    intro mismatch
    simp [step, M.bind_apply, getState, mismatch, unknown] at ran
  | _ => simp [more] at tail

/-- Only the real successful rejection state may seed the continuation. -/
def resume (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (capture : State w → Addr → Bool) (jobs : List Job) :
    Res w (ThenRejection.Observation × State w) → Res w (List (Val × State w))
  | .ok _ state => steps fuel valid capture jobs state
  | .throw value state => .throw value state
  | .unknown why state => .unknown why state
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- Both runs include the intermediate states, their exact residual jobs
and any non-success outcome, even if a later step stops. -/
theorem resume_staged_eq {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State w} (valid : State w → Addr → PromiseCapability → Bool)
    (cells : ThenRejection.Cells) (sourceRun : beforeJobs w display fuel source = .ok () final)
    (installation : (actual >>= (LinkedInput.installTemplates · templates)) = .ok installed)
    (readback : StartupTraceReadback installed display fuel module "progress"
      cells.progress final (.ok ()) (readCell cells.progress final))
    (capture : State w → Addr → Bool) (jobs : List Job) :
    (resume fuel valid capture jobs <$> ThenRejection.staged w valid cells display fuel actual templates) =
      .ok (resume fuel valid capture jobs (ThenRejection.run w valid cells display fuel source)) := by
  rw [ThenRejection.staged_eq valid cells sourceRun installation readback]
  rfl

end EsmSplit.Approaches.Operations.ReactionTrace

end
