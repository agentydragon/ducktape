module

public import Operations.OrderedMachine
public import Operations.GraphRealization
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.SuspendExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink OrderedMachine

variable {p q : Program} {w : World} {d : Display}

/-- Bridge only literal initializers to the ordinary evaluator. In particular,
the ordinary evaluator need never step the suspending call in the suffix. -/
private theorem literal (env : Env) (x : Name) (a : Float) (n : Nat) :
    (Machine.execStmt true (n+8) env (.decl .const x (.num a)) : M w Flow) =
      execStmt 2 env (.decl .const x (.num a)) := by
  let finish (m : M w Unit) :=
    (Machine.Next.over [] <$> Machine.guarded (do m; Machine.give (.flow .normal))) >>=
      Machine.run true (n+5) >>= Machine.Ret.flow?
  change finish (initVar env x (.num a)) = (initVar env x (.num a) >>= fun _ => pure .normal)
  generalize initVar env x (.num a) = m
  funext s
  simp only [finish, map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply]
  cases m s <;> rfl

def literals (us : List LinkedUnit) : Bool :=
  us.all fun u => u.stmt matches .decl .const _ (.num _)

private theorem cut {us : List LinkedUnit} (ok : literals us = true)
    (tail : List LinkedUnit) (n : Nat) :
    (Machine.runUnits true (n+8) (us ++ tail) : M w Unit) =
      (runUnits 2 us >>= fun _ => Machine.runUnits true (n+8) tail) := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [literals, List.all_cons, LinkedUnit.stmt, Bool.and_eq_true] at ok
    obtain ⟨shape, rest⟩ := ok
    split at shape
    · rw [List.cons_append, Machine.runUnits, literal, ih rest, runUnits, runUnit, bind_assoc]
    · contradiction

/-- A checked nonempty exchange on the actual linked prefix. The rest
must agree on captures and meet the machine's scope restriction. -/
structure Checked (p q : Program) where
  pair : CheckedProbePair p q
  ready : pair.before.ready = pair.after.ready
  root : pair.before.ready.region = 0
  count : Nat
  changed : ((active pair.before).take count).map LinkedUnit.id ≠
    ((active pair.after).take count).map LinkedUnit.id
  left : literals ((active pair.before).take count) = true
  right : literals ((active pair.after).take count) = true
  exchanged : ExactProjectedSwap.EqualRuns pair.before.ready
    ((active pair.before).take count) ((active pair.after).take count)
  tail : SameUnits ((active pair.before).drop count) ((active pair.after).drop count)
  scopes : compatible ((active pair.before).drop count) ((active pair.after).drop count) = true

def check (p q : Program) (count : Nat) : Except String (Checked p q) := do
  let pair ← checkProbePair p q
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "changed link state"
  let us := active pair.before
  let vs := active pair.after
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) | throw "non-root region"
  if same : (us.take count).map LinkedUnit.id = (vs.take count).map LinkedUnit.id then
    throw "unchanged prefix"
  else
    let .isTrue left := (inferInstance : Decidable (literals (us.take count) = true))
      | throw "unsupported source prefix"
    let .isTrue right := (inferInstance : Decidable (literals (vs.take count) = true))
      | throw "unsupported target prefix"
    let ⟨runs⟩ ← (ExactProjectedSwap.checkSchedule pair.before.ready
      (us.take count) (vs.take count)).mapError (·.reason)
    let some ⟨tail⟩ := sameUnits? (us.drop count) (vs.drop count)
      | throw "changed suffix"
    let .isTrue scopes := (inferInstance : Decidable (compatible (us.drop count) (vs.drop count) = true))
      | throw "unsupported suffix scope"
    return ⟨pair, ready, root, count, same, left, right, runs, tail, scopes⟩

def startup (l : CheckedLink p w d) (fuel : Nat) :=
  Machine.runUnits true fuel (unitsOf l.linked) l.ready

theorem Checked.beforeDrain (c : Checked p q) (w : World) (d : Display) (n : Nat) :
    startup (c.pair.before.forWorld w d) (n+8) = startup (c.pair.after.forWorld w d) (n+8) := by
  simp only [startup, CheckedLink.forWorld, ← c.ready]
  have root : (linkState w d c.pair.before.ready).region = 0 := c.root
  rw [filter_inert (n+6) (unitsOf c.pair.before.linked) _ root,
    filter_inert (n+6) (unitsOf c.pair.after.linked) _ root]
  change Machine.runUnits true (n+8) (active c.pair.before) _ =
    Machine.runUnits true (n+8) (active c.pair.after) _
  rw [← List.take_append_drop c.count (active c.pair.before),
    ← List.take_append_drop c.count (active c.pair.after), cut c.left, cut c.right,
    run_same c.tail c.scopes n, M.bind_apply, M.bind_apply, c.exchanged w d 2]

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

private theorem completes (l : CheckedLink p w d) {fuel : Nat} {paused final : State w}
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
    (c : Checked state.installed next.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name c.pair.before.linked = .ok cells)
    {paused : State w} {live result promise : Addr} {reject : Bool} {value answer : Val} {n : Nat}
    (hit : startup (c.pair.before.forWorld w next.startupDisplay) (n+8) = .ok () paused)
    (saved : waiting paused result promise reject = true)
    (done : observed cells live result promise value answer
      (Machine.drainJobs (n+8) (n+8) paused) = true) :
    (GraphRealization.decode input next tree >>= (LinkedInput.installTemplates · next.templates)) =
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
  have target := (c.beforeDrain w next.startupDisplay n).symm.trans hit
  refine ⟨?_, ?_, target, saved, published, final, resolve,
    perm.mem_iff.mp (lookup_mem named), perm.mem_iff.mp (lookup_mem returned),
    completes _ hit drain, completes _ target drain, read, identity, settled⟩
  · rw [decoded]
    exact GraphState.applyAll_installation initialized (GraphState.applyKeepGoing_accepted log)
  · rw [← baseline, ← strength]
    exact next.layout.holds

end EsmSplit.Approaches.Operations.SuspendExchange

end
