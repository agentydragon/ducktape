module

public import Operations.MachineDirectCall
public import Operations.Schedule
public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace EsmSplit.Approaches.Operations.RetainedWitness

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.RetainedCallback

/-- Keep the supplied slot and forward the actual callback outcome. -/
def host : World :=
  { ThrowingRegistration.host with talk := fun
    | .host "register" _ [.handle k] false, _ => (.call (.handle k) (.prim .undef) [], some k)
    | .threw e, st => (.throw e, st)
    | msg, st => ThrowingRegistration.host.talk msg st }

variable {source candidate : Program} {n k : Nat} {a : Addr}
    {handed next : State host} {p : Primitive} {raised : Bool}

/-- The host forwards this particular callback's actual answer. Either
branch keeps the entire state after reentry, including writes before a throw. -/
theorem forwarded
    (called : machineRequest (n + 3) (.call (.handle k) (.prim .undef) []) (withHostState handed (some k)) =
      if raised then .throw p.val next else .ok (.value (.prim p)) next) :
    MachineReply k (n + 4) (.host "register" (.prim .undef) [.handle k] false) handed
      (if raised then .error p.val else .ok p.val) next := by
  cases raised
  · refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
      (args := []) (next := next) (result := .ok (.value (.prim p))) rfl ?_ rfl (.done rfl rfl)
    simp only [attempt, called, Bool.false_eq_true, ↓reduceIte]
  · have reported : toldOf (.error p.val) next = .ok (.threw (.prim p)) next := by cases p <;> rfl
    refine .call (entered := withHostState handed (some k)) (receiver := .prim .undef)
      (args := []) rfl ?_ reported (.threw rfl rfl)
    simp only [attempt, called, ↓reduceIte]

/-- Use the ordered placement's saved machine proof for the candidate.
On success the source runs the attached suffix, then the FIFO checkpoint.
A callback throw skips both. A stop supplies no completed witness. -/
theorem runs (checked : Checked [] source candidate false) (saved : checked.placement.machine.isSome)
    {site : MachineSites.Cut host n .host} (hit : MachineSites.Reached source [] site)
    (callee : site.callee = .host "register") (argument : site.argument = .obj a)
    (route : hostFallback site.atCall "register" a) {o : Obj} (allocated : site.atCall.objAt a = some o)
    (sent : toW (.obj a) site.atCall = .ok (.handle k) handed)
    (called : machineRequest (n + 3) (.call (.handle k) (.prim .undef) []) (withHostState handed (some k)) =
      if raised then .throw p.val next else .ok (.value (.prim p)) next) :
    CallbackHandle.Holds handed k a o ∧
    let both := fun outcome => Machine.runProgram host [] (n + 15) source = outcome ∧
      Machine.runProgram host [] (n + 15) candidate = outcome
    if raised then both (.throw p.val next)
    else
      let tail := MachineSites.checkpoint (n + 15) (Machine.runUnits (n + 15) site.rest (site.after p.val next))
      (∀ t, tail = .ok () t → both (.ok () t)) ∧
      (∀ e t, tail = .throw e t → both (.throw e t)) := by
  obtain ⟨_, _, actual, held⟩ := CallbackHandle.handoff allocated
  rw [sent] at actual
  cases actual
  refine ⟨held, ?_⟩
  obtain ⟨pair, _, _, _, _, _⟩ := checked.orderedLinks
  have same := (checked.placement.machine.get saved).down.run
    (pair.before.forWorld host []) (pair.after.forWorld host []) (n+15) (.inl (by omega))
  have reply := forwarded (n := n) (raised := raised) (p := p) called
  have call := MachineDirectCall.dispatch callee argument route sent
  dsimp only
  rw [← same, hit.program, call, reply.converse]
  cases raised
  · exact ⟨fun _ h => ⟨h, h⟩, fun _ _ h => ⟨h, h⟩⟩
  · exact ⟨rfl, rfl⟩

end EsmSplit.Approaches.Operations.RetainedWitness

end
