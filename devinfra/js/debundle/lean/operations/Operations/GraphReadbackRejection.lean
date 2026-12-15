module

public import Operations.GraphReadbackThenStep

@[expose] public section

namespace EsmSplit.Approaches.Operations.ThenRejection

open CoreJS

/-- The test observes two writes and the rejection of a public derived
Promise. Keep the actual residual jobs, not just the queue length. -/
structure Observation where
  promise : Addr
  reason : Val
  progress : Val
  written : Val
  pending : Array Job
  deriving DecidableEq

structure Cells where
  progress : Addr
  written : Addr
  derived : Addr
  added : Addr
  append : Addr

variable {w : World}

/-- Only a language throw from the handler enters the reject path. In
particular, rejection runs in the state containing the handler's writes.
Keep that state so we can distinguish jobs enqueued by the handler from
those triggered by reject. A throw from reject itself is outside the catch. -/
def rejectThrow (fuel : Nat) (capability : PromiseCapability) (handler : Addr)
    (arg : Val) : M w (Val × State w) := do
  let job := Job.reaction .fulfill (some capability) (some (.obj handler)) arg
  let (completion, thrown) ← observeReaction fuel job "unsupported then reject result"
  let .error reason := completion | unknown "expected a throw from the then handler"
  pure (reason, thrown)

theorem rejectThrow_success {fuel : Nat} {capability : PromiseCapability}
    {handler : Addr} {arg reason : Val} {before thrown after : State w}
    (ok : rejectThrow fuel capability handler arg before = .ok (reason, thrown) after) :
    ∃ later, before.jobs.toList = .reaction .fulfill (some capability) (some (.obj handler)) arg :: later ∧
      Machine.call true fuel (.obj handler) .undef [arg] { before with jobs := later.toArray } =
        .throw reason thrown ∧
      Machine.call true fuel capability.reject .undef [reason] thrown = .ok .undef after := by
  cases ran : observeReaction fuel (.reaction .fulfill (some capability) (some (.obj handler)) arg) "unsupported then reject result" before with
  | ok pair settled =>
    obtain ⟨completion, mid⟩ := pair
    cases completion <;> simp [rejectThrow, M.bind_apply, ran, pure, unknown] at ok
    obtain ⟨⟨rfl, rfl⟩, rfl⟩ := ok
    exact observeReaction_calls ran
  | _ => simp [rejectThrow, M.bind_apply, ran] at ok

/-- One fulfilled reaction, bounded to a handler that throws. Neither
the old tail nor any jobs triggered by rejection are executed here. -/
def step (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (cells : Cells) : M w (Observation × State w) := do
  let .obj derived ← readCell cells.derived
    | unknown "expected an exported derived Promise"
  let (promise, capability, handler, arg) ← checkThenHead valid fun state handler =>
    match (state.objAt handler).bind Obj.code with
    | some (.closure _ captured _) =>
      captured.vars.lookup "progress" == some cells.progress &&
      captured.vars.lookup "written" == some cells.written &&
      captured.vars.lookup "added" == some cells.added &&
      captured.vars.lookup "append" == some cells.append
    | _ => false
  unless promise == derived do unknown "the queued capability does not target the exported Promise"
  let (reason, thrown) ← rejectThrow fuel capability handler arg
  let settled ← getNonProxyObj promise
  unless settled.promise == some (.rejected reason) do
    unknown "the capability did not reject its own Promise with the thrown value"
  let progress ← readCell cells.progress
  let written ← readCell cells.written
  pure ({ promise, reason, progress, written, pending := (← getState).jobs }, thrown)

/-- A startup throw is never interpreted as a reaction throw. -/
def run (w : World) (valid : State w → Addr → PromiseCapability → Bool) (cells : Cells)
    (display : Display) (fuel : Nat) (program : Program) : Res w (Observation × State w) :=
  match beforeJobs w display fuel program with
  | .ok () state => step fuel valid cells state
  | .throw value state => .throw value state
  | .unknown why state => .unknown why state
  | .fuel => .fuel
  | .violated promise => .violated promise

def staged (w : World) (valid : State w → Addr → PromiseCapability → Bool) (cells : Cells)
    (display : Display) (fuel : Nat) (actual : Except String Program)
    (templates : List LinkedInput.TemplateSite) : Except String (Res w (Observation × State w)) := do
  let program ← actual
  let installed ← LinkedInput.installTemplates program templates
  pure (run w valid cells display fuel installed)

/-- Transport the complete post-step result, including all cell reads,
the derived Promise and the still pending FIFO, to the decoded output. -/
theorem staged_eq {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State w} (valid : State w → Addr → PromiseCapability → Bool)
    (cells : Cells) (sourceRun : beforeJobs w display fuel source = .ok () final)
    (installation : (actual >>= (LinkedInput.installTemplates · templates)) = .ok installed)
    (readback : StartupTraceReadback installed display fuel module "progress"
      cells.progress final (.ok ()) (readCell cells.progress final)) :
    staged w valid cells display fuel actual templates =
      .ok (run w valid cells display fuel source) := by
  obtain ⟨_, _, _, _, _, installedRun, _⟩ := readback
  unfold staged
  rw [← bind_assoc, installation]
  change Except.ok (run w valid cells display fuel installed) = _
  simp [run, sourceRun, installedRun]

end EsmSplit.Approaches.Operations.ThenRejection

end
