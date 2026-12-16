module

public import Operations.MachineExchange
public import Operations.OrderedMachine
public import Operations.SharedPrefix
public import Operations.GraphRealization
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.StateMatch
public import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

namespace EsmSplit.Approaches.Operations.SuspendExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink OrderedMachine

variable {p q : Program} {w : World} {d : Display}

abbrev EqualPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit) :=
  ∀ w d, Machine.runUnits true (n+8) us (linkState w d ready) =
    Machine.runUnits true (n+8) vs (linkState w d ready)

/-- Both shared prefixes finish at the checked bound. Their states remain
fixed at larger bounds, so one probe exchange suffices for the family. -/
def uniformPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExactProjectedSwap.scriptFor us vs) :
    Except String (PLift (∀ m, n ≤ m → EqualPrefix ready m us vs)) := do
  if let some ⟨direct⟩ := MachineExchange.checkStatic? us vs plan then
    return ⟨fun m _ w d => congrFun (direct w m) (linkState w d ready)⟩
  let some ⟨_, left⟩ := SharedPrefix.check? ready n us | throw "unsupported source prefix"
  let some ⟨_, right⟩ := SharedPrefix.check? ready n vs | throw "unsupported target prefix"
  let some ⟨same⟩ := MachineExchange.checkSchedule? us vs n (linkState World.probe [] ready) plan
    | throw "unsupported machine exchange"
  return ⟨by
    intro m ge w d
    have le := Nat.add_le_add_right ge 8
    rcases Machine.Suspending.runUnits_le le us (linkState w d ready) with fuel | a
    · rw [left] at fuel; contradiction
    rcases Machine.Suspending.runUnits_le le vs (linkState w d ready) with fuel | b
    · rw [right] at fuel; contradiction
    rw [← a, ← b, left, right]
    rw [left, right] at same
    have transported := congrArg (linkState w d) (Res.ok.inj same).2
    exact congrArg (Res.ok ()) transported⟩

def checkPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExactProjectedSwap.scriptFor us vs) :
    Except String (PLift (EqualPrefix ready n us vs)) := do
  let ⟨same⟩ ← uniformPrefix ready n us vs plan
  return ⟨same n (Nat.le_refl n)⟩

/-- A checked nonempty exchange on the actual linked prefix. The rest
must agree on captures and meet the machine's scope restriction. -/
structure Checked (p q : Program) (n : Nat) where
  pair : CheckedProbePair p q
  ready : pair.before.ready = pair.after.ready
  root : pair.before.ready.region = 0
  count : Nat
  changed : ((active pair.before).take count).map LinkedUnit.id ≠
    ((active pair.after).take count).map LinkedUnit.id
  exchanged : EqualPrefix pair.before.ready n
    ((active pair.before).take count) ((active pair.after).take count)
  tail : SameUnits ((active pair.before).drop count) ((active pair.after).drop count)
  scopes : compatible ((active pair.before).drop count) ((active pair.after).drop count) = true

def check (p q : Program) (count n : Nat) : Except String (Checked p q n) := do
  let pair ← checkProbePair p q
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "changed link state"
  let us := active pair.before
  let vs := active pair.after
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) | throw "non-root region"
  if same : (us.take count).map LinkedUnit.id = (vs.take count).map LinkedUnit.id then
    throw "unchanged prefix"
  else
    let ⟨runs⟩ ← checkPrefix pair.before.ready n (us.take count) (vs.take count)
    let some ⟨tail⟩ := sameUnits? (us.drop count) (vs.drop count)
      | throw "changed suffix"
    let .isTrue scopes := (inferInstance : Decidable (compatible (us.drop count) (vs.drop count) = true))
      | throw "unsupported suffix scope"
    return ⟨pair, ready, root, count, same, runs, tail, scopes⟩

def startup (l : CheckedLink p w d) (fuel : Nat) :=
  Machine.runUnits true fuel (unitsOf l.linked) l.ready

theorem Checked.beforeDrain {n : Nat} (c : Checked p q n) (w : World) (d : Display) :
    startup (c.pair.before.forWorld w d) (n+8) = startup (c.pair.after.forWorld w d) (n+8) := by
  simp only [startup, CheckedLink.forWorld, ← c.ready]
  have root : (linkState w d c.pair.before.ready).region = 0 := c.root
  rw [filter_inert (n+6) (unitsOf c.pair.before.linked) _ root,
    filter_inert (n+6) (unitsOf c.pair.after.linked) _ root]
  change Machine.runUnits true (n+8) (active c.pair.before) _ =
    Machine.runUnits true (n+8) (active c.pair.after) _
  rw [← List.take_append_drop c.count (active c.pair.before),
    ← List.take_append_drop c.count (active c.pair.after), MachineExchange.append, MachineExchange.append,
    run_same c.tail c.scopes n, M.bind_apply, M.bind_apply, c.exchanged w d]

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
    Machine.runProgram true w d fuel p = .ok () final := by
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
    {n : Nat} (c : Checked state.installed next.layout.installed n)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name c.pair.before.linked = .ok cells)
    {paused : State w} {live result promise : Addr} {reject : Bool} {value answer : Val}
    (hit : startup (c.pair.before.forWorld w next.startupDisplay) (n+8) = .ok () paused)
    (saved : waiting paused result promise reject = true)
    (done : observed cells live result promise value answer
      (Machine.drainJobs (n+8) (n+8) paused) = true) :
    reinstall (GraphRealization.decode input next tree) next.templates =
      .ok next.layout.installed ∧
    Strength.Holds .allOutcomes (HostPromise.Worlds next.promises) state.installed next.layout.installed ∧
    startup (c.pair.after.forWorld w next.startupDisplay) (n+8) = .ok () paused ∧
    waiting paused result promise reject = true ∧
    ∃ published final,
      EntryExports.resolve original.name c.pair.after.linked = .ok published ∧
      ("live", live) ∈ published ∧ ("result", result) ∈ published ∧
      Machine.runProgram true w next.startupDisplay (n+8) state.installed = .ok () final ∧
      Machine.runProgram true w next.startupDisplay (n+8) next.layout.installed = .ok () final ∧
      readCell live final = .ok value final ∧ readCell result final = .ok (.obj promise) final ∧
      (final.objAt promise).bind Obj.promise = some (.fulfilled answer) := by
  have baseline := GraphState.applyKeepGoing_baseline log
  have exports : PreservesPublicExports state.before.modules state.installed next.layout.installed := by
    rw [← (GraphState.applyKeepGoing_context log).1, ← baseline]
    exact next.preservesPublicExports
  obtain ⟨published, resolve, perm⟩ :=
    exports c.pair.before c.pair.after original member cells resolved
  obtain ⟨named, returned, final, drain, read, identity, settled⟩ := observed_success done
  have target := (c.beforeDrain w next.startupDisplay).symm.trans hit
  refine ⟨?_, ?_, target, saved, published, final, resolve,
    perm.mem_iff.mp (lookup_mem named), perm.mem_iff.mp (lookup_mem returned),
    completes _ hit drain, completes _ target drain, read, identity, settled⟩
  · rw [decoded]
    exact GraphState.applyAll_installation initialized (GraphState.applyKeepGoing_accepted log)
  · rw [← baseline, ← strength]
    exact next.layout.holds

end EsmSplit.Approaches.Operations.SuspendExchange

end
