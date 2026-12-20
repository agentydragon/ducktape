module

public import Operations.Graph.Readback.ThenStep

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
    Machine.stepJob fuel before = .ok (some (.reaction .fulfill (some capability) (some (.obj handler)) arg,
      ⟨.error reason, thrown, some .undef⟩)) after ∧
    ∃ later, before.jobs.toList = .reaction .fulfill (some capability) (some (.obj handler)) arg :: later ∧
      Machine.call fuel (.obj handler) .undef [arg] { before with jobs := later.toArray } =
        .throw reason thrown ∧
      Machine.call fuel capability.reject .undef [reason] thrown = .ok .undef after := by
  unfold rejectThrow at ok
  rw [M.bind_result] at ok
  obtain ⟨⟨completion, mid⟩, settled, ran, done⟩ := Res.bindM_ok ok
  cases completion <;> simp [pure, unknown] at done
  obtain ⟨⟨rfl, rfl⟩, rfl⟩ := done
  refine ⟨?_, observeReaction_calls ran⟩
  obtain ⟨checked, result, rfl⟩ := observeReaction_success ran
  rw [← result]
  exact checked.ran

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

/-- The public reads bracket exactly one machine dispatch. A rejected
Promise here comes from a handler throw with a successful reject call. -/
theorem step_success {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {cells : Cells} {before thrown after : State w} {o : Observation}
    (ok : step fuel valid cells before = .ok (o, thrown) after) :
    fuel ≠ 0 ∧
    (∃ job, Machine.stepJob fuel before =
      .ok (some (job, ⟨.error o.reason, thrown, some .undef⟩)) after) ∧
    readCell cells.derived before = .ok (.obj o.promise) before ∧
    (after.objAt o.promise).bind Obj.promise = some (.rejected o.reason) ∧
    readCell cells.progress after = .ok o.progress after ∧
    readCell cells.written after = .ok o.written after ∧
    o.pending = after.jobs := by
  unfold step at ok
  obtain ⟨address, start, binding, rest⟩ := bind_ok ok
  have unchanged := readCell_same binding
  subst start
  cases address <;> try cases rest
  rename_i derived
  obtain ⟨⟨promise, cap, handler, arg⟩, ready, taken, tail⟩ := bind_ok rest
  have sameReady := checkReactionHead_same taken
  subst ready
  by_cases same : promise = derived
  case neg => simp [same, M.bind_apply, unknown] at tail
  subst derived
  simp at tail
  obtain ⟨⟨reason, mid⟩, settled, rejected, more⟩ := bind_ok tail
  obtain ⟨obj, seen, read, reads⟩ := bind_ok more
  obtain ⟨found, _, sameState⟩ := getNonProxyObj_ok read
  subst seen
  by_cases slot : obj.promise = some (.rejected reason)
  case neg => simp [slot] at reads; cases reads
  simp [slot] at reads
  obtain ⟨progress, s, live, next⟩ := bind_ok reads
  have sameLive := readCell_same live
  subst s
  obtain ⟨written, t, write, done⟩ := bind_ok next
  have sameWrite := readCell_same write
  subst t
  change Res.ok (Observation.mk promise reason progress written settled.jobs, mid) settled =
    Res.ok (o, thrown) after at done
  cases done
  obtain ⟨ran, _, _, called, _⟩ := rejectThrow_success rejected
  refine ⟨?_, ⟨_, ran⟩, binding, ?_, live, write, rfl⟩
  · intro zero
    subst fuel
    rw [Machine.call] at called
    cases called
  · simp [found, slot]

/-- Spend one dispatch on the rejection, including when a later job stops. -/
theorem step_drain {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {cells : Cells} {before thrown after : State w} {o : Observation}
    (ok : step fuel valid cells before = .ok (o, thrown) after) :
    Machine.drainJobs fuel fuel before = Machine.drainJobs fuel (fuel - 1) after := by
  obtain ⟨positive, ⟨_, ran⟩, _⟩ := step_success ok
  cases fuel with
  | zero => contradiction
  | succ budget => exact Machine.drainJobs_of_stepJob ran

/-- A startup throw is never interpreted as a reaction throw. -/
def run (w : World) (valid : State w → Addr → PromiseCapability → Bool) (cells : Cells)
    (display : Display) (fuel : Nat) (program : Program) : Res w (Observation × State w) :=
  (beforeJobs w display fuel program).bindM fun _ => step fuel valid cells

def staged (w : World) (valid : State w → Addr → PromiseCapability → Bool) (cells : Cells)
    (display : Display) (fuel : Nat) (actual : Except String Program)
    (templates : List LinkedInput.TemplateSite) : Except String (Res w (Observation × State w)) := do
  let installed ← reinstall actual templates
  pure (run w valid cells display fuel installed)

/-- Plug a successful staged rejection back into the installed program.
The dispatch consumed one job. Its successors may still stop, throw or
exhaust the remaining budget, with the per-call fuel unchanged. -/
theorem staged_production {actual : Except String Program} {templates : List LinkedInput.TemplateSite}
    {installed : Program} {display : Display} {fuel : Nat}
    {valid : State w → Addr → PromiseCapability → Bool} {cells : Cells}
    {o : Observation} {thrown after : State w}
    (installation : reinstall actual templates = .ok installed)
    (ok : staged w valid cells display fuel actual templates = .ok (.ok (o, thrown) after)) :
    Machine.runProgram w display fuel installed = Machine.drainJobs fuel (fuel - 1) after := by
  unfold staged at ok
  rw [installation] at ok
  change Except.ok (run w valid cells display fuel installed) = _ at ok
  have success := Except.ok.inj ok
  unfold run at success
  obtain ⟨_, before, startup, stepped⟩ := Res.bindM_ok success
  rw [MachineCheckpoint.finish, startup]
  exact step_drain stepped

/-- Transport the complete post-step result, including all cell reads,
the derived Promise and the still pending FIFO, to the decoded output. -/
theorem staged_eq {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State w} (valid : State w → Addr → PromiseCapability → Bool)
    (cells : Cells) (sourceRun : beforeJobs w display fuel source = .ok () final)
    (installation : reinstall actual templates = .ok installed)
    (readback : StartupTraceReadback installed display fuel module "progress"
      cells.progress final (.ok ()) (readCell cells.progress final)) :
    staged w valid cells display fuel actual templates =
      .ok (run w valid cells display fuel source) := by
  obtain ⟨_, _, _, _, _, installedRun, _⟩ := readback
  unfold staged
  rw [installation]
  change Except.ok (run w valid cells display fuel installed) = _
  simp [run, sourceRun, installedRun]

end EsmSplit.Approaches.Operations.ThenRejection

end
