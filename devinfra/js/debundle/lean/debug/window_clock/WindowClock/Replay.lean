module

public import Operations.Deployment

@[expose] public section

namespace WindowClock

open CoreJS EsmSplit.Approaches.Operations

def message : Told := .host IntrinsicName.dateNow (.host "Date") [] false

theorem clock (tape : StartupReplay) (input : StartupReplay.State) :
    tape.services.clock input =
      tape.now[input.nowConsumed]?.map fun ms =>
        (Float.ofNat ms, {input with nowConsumed := input.nowConsumed + 1}) := rfl

def advanced (r : ReplayWindowState) : ReplayWindowState :=
  {r with
    calls := r.calls.push "Date.now"
    input := {r.input with nowConsumed := r.input.nowConsumed + 1}}

/-- Window specialization leaves this dispatch intact. Neither outcome
disturbs any pending frames, prior calls, or other input cursors. -/
theorem dispatch (d : WindowDeployment) (r : ReplayWindowState)
    (declined : Startup.startFunction d.startup message r.toWindow = none) :
    d.world.talk message r =
      match d.replay.now[r.input.nowConsumed]? with
      | some ms => (.done (.prim (.num (Float.ofNat ms))), advanced r)
      | none => (.unknown "Date.now exhausted the deployment input", r) := by
  change (Startup.worldWith d.startup d.replay.services).talk message r = _
  unfold message at *
  simp only [Startup.worldWith, HostDispatch.talk, declined, ECMAScriptStartup.start,
    show ECMAScriptStartup.call? IntrinsicName.dateNow = some .dateNow from rfl, clock]
  cases d.replay.now[r.input.nowConsumed]? <;> rfl

end WindowClock

end
