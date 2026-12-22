module

public import Operations.Host.Preservation
public import Operations.Machine.Compose
public import Operations.Machine.NestedArray
public import Operations.Machine.Derived
public import Operations.Machine.Factory
public import Operations.WeakMapMachine

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

open RecordRotation

/-- Evaluate a short declaration sequence above its threshold. A
nested literal needs a replay budget but has no crossed peer here. -/
structure Completed (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ w, HostPromise.Worlds ps w → ∀ d n, threshold ≤ n+2 →
    Machine.runUnits (n+2) us (linkState w d s) = .ok () (linkState w d next)

structure CompletionStep (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ w, HostPromise.Worlds ps w → ∀ d n, threshold ≤ n+2 →
    step (n+2) u (linkState w d s) = .ok .normal (linkState w d next)

/-- A sufficient bound admits every exact row, plus laws that only
certify completion above the supplied bound. -/
def completionStep? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option (CompletionStep ps s u) := do
  let native := ps.contains .nativeArrayIteration && (nativeArrayIteration? s).isSome
  if let some ⟨_, b⟩ := Statement.step? native ps s u then
    return ⟨b.threshold, b.next, fun w hw d n enough =>
      (b.run (n+2) w (fun _ => hw) d).trans (ite_eq_right (by omega))⟩
  if let some ⟨mid, ⟨first⟩⟩ := WeakMapMachine.row? ps s u then
    return ⟨24, mid, fun w hw d n enough => first w hw d (n+2) enough⟩
  let b ← MachineNestedArray.plan? (u.id+1) s u <|> MachineFactory.plan? (u.id+1) s u <|>
    MachineDerived.plan? (u.id+1) s u
  return ⟨b.ticks, b.next, by
    intro w hw d n enough
    obtain ⟨_,_,start,replay⟩ := b.proof w
    exact (replay _ ⟨fun _ _ => ⟨rfl,rfl⟩⟩ (by simp) (n+2) enough).symm.trans (start d)⟩

def completionLaws (ps : List HostPromise) : Compose.Laws (CompletionStep ps) (Completed ps) where
  check := completionStep? ps
  next := fun b => b.next
  empty := fun s => ⟨0,s,fun _ _ _ _ _ => rfl⟩
  prepend := fun head tail => ⟨max head.threshold tail.threshold,tail.next,by
    intro w hw d n enough
    rw [cons, M.bind_apply, head.run w hw d n (by omega)]
    exact tail.run w hw d n (by omega)⟩

def complete? (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) :
    Option (Completed ps s us) := do
  let f := (completionLaws ps).scan s us
  if h : f.rest = [] then
    have same : f.done = us := by simpa only [h, List.append_nil] using f.split.symm
    return cast (congrArg (Completed ps s) same) f.budget
  else none

end EsmSplit.Approaches.Operations.HostRotation
end
