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

variable {w : World}

/-- Only a language throw from the handler enters the reject path. In
particular, rejection runs in the state containing the handler's writes.
A throw from reject itself is outside the catch. -/
def rejectThrow (fuel : Nat) (capability : PromiseCapability) (handler : Addr)
    (arg : Val) : M w Val := do
  let .error reason ← attempt (callFn fuel (.obj handler) .undef [arg])
    | unknown "expected a throw from the then handler"
  let .undef ← callFn fuel capability.reject .undef [reason]
    | unknown "unsupported then reject result"
  pure reason

theorem rejectThrow_success {fuel : Nat} {capability : PromiseCapability}
    {handler : Addr} {arg reason : Val} {before after : State w}
    (ok : rejectThrow fuel capability handler arg before = .ok reason after) :
    ∃ thrown, callFn fuel (.obj handler) .undef [arg] before = .throw reason thrown ∧
      callFn fuel capability.reject .undef [reason] thrown = .ok .undef after := by
  unfold rejectThrow at ok
  cases invoked : callFn fuel (.obj handler) .undef [arg] before with
  | throw value thrown =>
    simp only [M.bind_apply, attempt, invoked] at ok
    cases rejected : callFn fuel capability.reject .undef [value] thrown with
    | ok result settled =>
      cases result <;> simp [rejected, pure, unknown] at ok
      obtain ⟨rfl, rfl⟩ := ok
      exact ⟨thrown, rfl, rejected⟩
    | _ => simp [rejected] at ok
  | _ => simp [M.bind_apply, attempt, invoked, unknown] at ok

/-- One fulfilled reaction, bounded to a handler that throws. Neither
the old tail nor any jobs triggered by rejection are executed here. -/
def step (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (cells : Cells) : M w Observation := do
  let .obj derived ← readCell cells.derived
    | unknown "expected an exported derived Promise"
  let (promise, capability, handler, arg) ← takeThenHead valid fun state handler =>
    match (state.objAt handler).bind Obj.code with
    | some (.closure _ captured _) =>
      captured.vars.lookup "progress" == some cells.progress &&
      captured.vars.lookup "written" == some cells.written
    | _ => false
  unless promise == derived do unknown "the queued capability does not target the exported Promise"
  let reason ← rejectThrow fuel capability handler arg
  let settled ← getNonProxyObj promise
  unless settled.promise == some (.rejected reason) do
    unknown "the capability did not reject its own Promise with the thrown value"
  let progress ← readCell cells.progress
  let written ← readCell cells.written
  pure { promise, reason, progress, written, pending := (← getState).jobs }

/-- A startup throw is never interpreted as a reaction throw. -/
def run (w : World) (valid : State w → Addr → PromiseCapability → Bool) (cells : Cells)
    (display : Display) (fuel : Nat) (program : Program) : Res w Observation :=
  match runProgram w display fuel program with
  | .ok () state => step fuel valid cells state
  | .throw value state => .throw value state
  | .unknown why state => .unknown why state
  | .fuel => .fuel
  | .violated promise => .violated promise

def staged (w : World) (valid : State w → Addr → PromiseCapability → Bool) (cells : Cells)
    (display : Display) (fuel : Nat) (actual : Except String Program)
    (templates : List LinkedInput.TemplateSite) : Except String (Res w Observation) := do
  let program ← actual
  let installed ← LinkedInput.installTemplates program templates
  pure (run w valid cells display fuel installed)

/-- Transport the complete post-step result, including all cell reads,
the derived Promise and the still pending FIFO, to the decoded output. -/
theorem staged_eq {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State w} (valid : State w → Addr → PromiseCapability → Bool)
    (cells : Cells) (sourceRun : runProgram w display fuel source = .ok () final)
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
