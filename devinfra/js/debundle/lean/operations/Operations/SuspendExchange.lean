module

public import Operations.MachineExchange
public import Operations.MachinePrefix
public import Operations.MachineSchedule
public import Operations.OrderedMachine
public import Operations.GraphRealization
public import EsmSplit.CoreJS.ExactProjectedSwap

@[expose] public section

namespace EsmSplit.Approaches.Operations.SuspendExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink OrderedMachine

variable {p : Program} {w : World} {d : Display}

/-- A static exchange works as soon as inert rows can be skipped.
For reached reads, compare the post-states at the probe bound, then
use each prefix's exhaustion threshold at every requested budget. -/
def budgetPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExactProjectedSwap.scriptFor us vs) :
    Except String (PLift (∀ w d k, n+6 ≤ k ∨ n = 0 →
      Machine.runUnits (k+2) us (linkState w d ready) =
      Machine.runUnits (k+2) vs (linkState w d ready))) := do
  if let some ⟨direct⟩ := MachineExchange.checkStatic? us vs plan then
    return ⟨fun w d k _ => congrFun (direct w k) (linkState w d ready)⟩
  let some ⟨_, left⟩ := MachinePrefix.checkBudget? ready n us | throw "unsupported source prefix"
  let some ⟨_, right⟩ := MachinePrefix.checkBudget? ready n vs | throw "unsupported target prefix"
  let .isTrue empty := (inferInstance : Decidable (us.isEmpty = vs.isEmpty))
    | throw "different prefix exhaustion"
  let some ⟨same⟩ := MachineExchange.checkSchedule? us vs n (linkState World.probe [] ready) plan
    | throw "unsupported machine exchange"
  return ⟨by
    intro w d k bound
    have enough : n+6 ≤ n+6 ∨ n = 0 := .inl (Nat.le_refl _)
    rw [left World.probe [] (n+6) enough, right World.probe [] (n+6) enough] at same
    simp only [show ¬ n+6 < 2 by omega, false_and, ↓reduceIte] at same
    have transported := congrArg (linkState w d) (Res.ok.inj same).2
    rw [left w d k bound, right w d k bound, empty]
    split
    · rfl
    · exact congrArg (Res.ok ()) transported⟩

def uniformPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExactProjectedSwap.scriptFor us vs) :
    Except String (PLift (∀ m, n ≤ m → MachineFamily.EqualPrefix ready m us vs)) := do
  let ⟨same⟩ ← budgetPrefix ready n us vs plan
  return ⟨fun m ge w d => same w d (m+6) (.inl (Nat.add_le_add_right ge 6))⟩

def checkPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExactProjectedSwap.scriptFor us vs) :
    Except String (PLift (MachineFamily.EqualPrefix ready n us vs)) := do
  let ⟨same⟩ ← uniformPrefix ready n us vs plan
  return ⟨same n (Nat.le_refl n)⟩

def startup (l : CheckedLink p w d) (fuel : Nat) :=
  Machine.runUnits fuel (unitsOf l.linked) l.ready

/-- The saved activation must be the unique pending reaction and target
the returned promise. The flag distinguishes normal resume from unwinding. -/
def waiting (s : State w) (result promise : Addr) (reject : Bool) : Bool :=
  (s.cellAt result).bind Binding.value == some (.obj promise) &&
  (s.objAt promise).bind Obj.promise == some (.pending []) &&
  match s.jobs.toList with
  | [.reaction kind none (some handler) _] =>
    kind == (if reject then .reject else .fulfill) &&
    match Machine.continuation? handler s with
    | .ok (some (frames, target, rejected)) _ =>
      !frames.isEmpty && target == promise && rejected == reject
    | _ => false
  | _ => false

theorem completes (l : CheckedLink p w d) {fuel : Nat} {paused final : State w}
    (hit : startup l fuel = .ok () paused)
    (done : Machine.drainJobs fuel fuel paused = .ok () final) :
    Machine.runProgram w d fuel p = .ok () final := by
  unfold startup at hit
  simp only [Machine.runProgram, M.bind_apply, l.equation, hit, done]

/-- Only the source runs. The accepted graph log supplies installation
and the export permutation. The checked exchange transports the full
state (including the saved frames) *before* the common FIFO drain. -/
theorem staged {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (log : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (strength : next.layout.strength = .allOutcomes)
    {tree : EsmSplit.ModuleFiles.Readback}
    (decoded : GraphRealization.decode input next tree = .ok next.checked.program)
    (before : CheckedLink state.installed w next.startupDisplay)
    (after : CheckedLink next.layout.installed w next.startupDisplay)
    {fuel : Nat} (same : startup before fuel = startup after fuel)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name before.linked = .ok cells)
    {paused : State w} {live result promise : Addr} {reject : Bool} {value answer : Val}
    (hit : startup before fuel = .ok () paused)
    (saved : waiting paused result promise reject = true)
    (done : observed cells live result promise value answer
      (Machine.drainJobs fuel fuel paused) = true) :
    reinstall (GraphRealization.decode input next tree) next.templates =
      .ok next.layout.installed ∧
    Strength.Holds .allOutcomes (HostPromise.Worlds next.promises) state.installed next.layout.installed ∧
    startup after fuel = .ok () paused ∧
    waiting paused result promise reject = true ∧
    ∃ published final,
      EntryExports.resolve original.name after.linked = .ok published ∧
      ("live", live) ∈ published ∧ ("result", result) ∈ published ∧
      Machine.runProgram w next.startupDisplay fuel state.installed = .ok () final ∧
      Machine.runProgram w next.startupDisplay fuel next.layout.installed = .ok () final ∧
      readCell live final = .ok value final ∧ readCell result final = .ok (.obj promise) final ∧
      (final.objAt promise).bind Obj.promise = some (.fulfilled answer) := by
  have baseline := GraphState.applyKeepGoing_baseline log
  have exports : PreservesPublicExports state.before.modules state.installed next.layout.installed := by
    rw [← (GraphState.applyKeepGoing_context log).1, ← baseline]
    exact next.preservesPublicExports
  obtain ⟨published, resolve, perm⟩ :=
    exports before after original member cells resolved
  obtain ⟨named, returned, final, drain, read, identity, settled⟩ := observed_success done
  have target := same.symm.trans hit
  refine ⟨?_, ?_, target, saved, published, final, resolve,
    perm.mem_iff.mp (lookup_mem named), perm.mem_iff.mp (lookup_mem returned),
    completes _ hit drain, completes _ target drain, read, identity, settled⟩
  · rw [decoded]
    exact GraphState.applyAll_installation initialized (GraphState.applyKeepGoing_accepted log)
  · rw [← baseline, ← strength]
    exact next.layout.holds

end EsmSplit.Approaches.Operations.SuspendExchange

end
