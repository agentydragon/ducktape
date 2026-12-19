module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.ProjectedStop
open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

/-- An unresolved import stops module evaluation before a request or a reaction.
Only literal lexical writes may precede it. Nothing after it is executed. -/
inductive Rows : List LinkedUnit → Prop where
  | stop : Rows ((i, .expr (.prim (.unresolvedImport importer specifier) []), env) :: tail)
  | write {i : Nat} {env : Env} {name : Name} {c : Addr} {e : Expr} {v : Val} {kind : DeclKind}
      {tail : List LinkedUnit} (bound : env.vars.lookup name = some c) (literal : e.literalValue? = some v)
      (lex : kind ≠ .var) (rest : Rows tail) : Rows ((i, .decl kind name e, env) :: tail)

def rows? : (us : List LinkedUnit) → Option (PLift (Rows us))
  | (_, .expr (.prim (.unresolvedImport ..) []), _) :: _ => some ⟨.stop⟩
  | (_, .decl kind name e, env) :: tail => do
    if lex : kind ≠ .var then
      let ⟨_, bound⟩ ← (env.vars.lookup name).attach
      let ⟨_, literal⟩ ← e.literalValue?.attach
      let ⟨rest⟩ ← rows? tail
      return ⟨.write bound literal lex rest⟩
    else none
  | _ => none

/-- The states at the two stops can differ. Each run keeps its own output,
host and queued work; this rule does not discard a pending queue. -/
theorem Rows.run (h : Rows us) (s : State w) :
    ∃ why t, Machine.runUnits 4 us s = .unknown why t ∧
      t.out = s.out ∧ t.world = s.world ∧ t.jobs = s.jobs := by
  induction h generalizing s with
  | stop => exact ⟨_, _, rfl, rfl, rfl, rfl⟩
  | @write i env name c e v kind tail bound literal lex rest ih =>
    have step := SharedPrefix.literalWrite (s := s) (id := i) lex bound literal 2
    rw [ite_eq_right (by decide)] at step
    obtain ⟨why, t, ran, out, host, jobs⟩ := ih {s.assign c v with region := 0}
    exact ⟨why, t, by simp only [Machine.runUnits, M.bind_apply, step]; exact ran, out, host, jobs⟩

private theorem snapshot_unrooted {s : State w} (handed : s.world.handed = #[]) (jobs : s.jobs = #[]) :
    snapshot s .undef = ⟨s.out, s.world, fun _ => none, #[], fun _ => none⟩ := by
  apply snapshot_empty.mpr
  refine ⟨rfl, rfl, jobs, ?_⟩
  funext n
  apply ite_eq_right
  intro exposed
  induction exposed with
  | handed mem => simp [handed] at mem
  | thrown mem => simp [Val.nodes] at mem
  | edge _ _ ih => exact ih

/-- Lift the row proof through the actual link and production checkpoint.
The abrupt exit skips the drain. The empty FIFO here follows from entry via
the link; it is not an assumption about a state reached after a prefix. -/
theorem Rows.ends (link : CheckedLink p World.probe []) (h : Rows (unitsOf link.linked))
    (hidden : link.ready.world.handed = #[]) (w : World) (d : Display) :
    ∃ why t, Machine.Suspending.Ends w d p (.unknown why t) ∧
      snapshot t .undef = ⟨link.ready.out, ⟨w.init, #[]⟩, fun _ => none, #[], fun _ => none⟩ := by
  obtain ⟨why, t, run, out, host, jobs⟩ := h.run (linkState w d link.ready)
  refine ⟨why, t, ⟨4, ?_, by simp⟩, ?_⟩
  · simp only [Machine.runProgram, M.bind_apply, link_from_probe link w d, run]
  · have quiet : t.world = ⟨w.init, #[]⟩ := by rw [host]; simp [linkState, hidden]
    rw [snapshot_unrooted (by rw [quiet]) jobs, out, quiet]
    rfl

/-- Consume the saved row witnesses at the checked links. Each side has a
nonfuel terminal result, so another budget cannot expose a different stop. -/
theorem sameStop (pair : CheckedProbePair p q) (ps : List HostPromise)
    (left : Rows (unitsOf pair.before.linked)) (right : Rows (unitsOf pair.after.linked))
    (hidden : pair.before.ready.world.handed = #[] ∧ pair.after.ready.world.handed = #[])
    (out : pair.before.ready.out = pair.after.ready.out) :
    Machine.Suspending.SameExit (HostPromise.Worlds ps) p q .stop := by
  intro w _ d obs
  obtain ⟨_, _, l, ls⟩ := left.ends pair.before hidden.1 w d
  obtain ⟨_, _, r, rs⟩ := right.ends pair.after hidden.2 w d
  rw [Machine.Suspending.reaches_iff l, Machine.Suspending.reaches_iff r]
  simp only [Observes, ls, rs, out]

/-- Both runs stop, so neither can finish normally or throw. Comparing
the two stop snapshots is a separate obligation on the same linked rows. -/
theorem equivalent (pair : CheckedProbePair p q) (ps : List HostPromise)
    (left : Rows (unitsOf pair.before.linked)) (right : Rows (unitsOf pair.after.linked))
    (hidden : pair.before.ready.world.handed = #[] ∧ pair.after.ready.world.handed = #[])
    (out : pair.before.ready.out = pair.after.ready.out) :
    Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q := by
  refine Machine.Suspending.Equivalent.withStop
    (Machine.Suspending.Equivalent.endings_of_unknown ?_) (sameStop pair ps left right hidden out)
  intro w _ d
  obtain ⟨_, _, l, _⟩ := left.ends pair.before hidden.1 w d
  obtain ⟨_, _, r, _⟩ := right.ends pair.after hidden.2 w d
  exact ⟨⟨_, _, l⟩, ⟨_, _, r⟩⟩

/-- Reuse export identity from the linked verdict. Inspect each schedule
once; neither the evaluator nor a search for sufficient fuel is needed. -/
def check? (pair : CheckedProbePair p q) (ps : List HostPromise) (exports : SameExports p q) :
    Option (PLift (SameExports p q ∧ Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  let ⟨left⟩ ← rows? (unitsOf pair.before.linked)
  let ⟨right⟩ ← rows? (unitsOf pair.after.linked)
  if ok : pair.before.ready.world.handed = #[] ∧ pair.after.ready.world.handed = #[] ∧
      pair.before.ready.out = pair.after.ready.out then
    return ⟨exports, equivalent pair ps left right ⟨ok.1, ok.2.1⟩ ok.2.2⟩
  else none

end EsmSplit.Approaches.Operations.ProjectedStop

end
