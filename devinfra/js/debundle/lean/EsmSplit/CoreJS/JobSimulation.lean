module

public import EsmSplit.CoreJS.Interaction
public import EsmSplit.CoreJS.JobPrefix

@[expose] public section

namespace CoreJS.Machine.JobSimulation

open Interaction

/-- Keep the dequeued job rooted until its resolver finishes. -/
def inputs : Job → List Val
  | .reaction _ cap handler arg =>
    arg :: handler.toList ++ cap.toList.flatMap fun c => [c.promise, c.resolve, c.reject]
  | .microtask callback => [callback]
  | .resolveThenable p receiver method => [.obj p, receiver, method]

def output : Except Val Val → Val
  | .ok v | .error v => v

inductive Event where
  | dispatch (job : Job)
  | returned (completion : Except Val Val)
  | settled (answer : Option Val)

def contract (roots : List Val) : Contract Event Unit Unit where
  admits := fun _ _ => True
  resultRoots := fun _ => []
  publicRoots := roots

inductive Cursor (W : World) where
  | ready (jobs : List Job) (s : State W)
  | invoke (job : Job) (rest : List Job) (s : State W)
  | settle (job : Job) (rest : List Job) (result : ReactionResult W) (s : State W)

variable {W : World}

/-- Acknowledgements expose machine boundaries, not opportunities to
replace the head or supply a result. A prefix ends before any further drain. -/
def next (fuel : Nat) : Cursor W → Step W (Cursor W) Event Unit Unit
  | .ready [] s => .finish (.ok () s)
  | .ready (job :: rest) s =>
    .ask (.dispatch job) (inputs job) s fun _ => some (.invoke job rest s)
  | .invoke job rest s =>
    match stepExpectedJob fuel job s with
    | .ok r t => .ask (.returned r.completion) (output r.completion :: inputs job)
        r.returned fun _ => some (.settle job rest r t)
    | .throw v t => .finish (.throw v t)
    | .unknown why t => .finish (.unknown why t)
    | .violated name => .finish (.violated name)
    | .fuel => .finish .fuel
  | .settle job rest r t =>
    .ask (.settled r.resolverResult) (r.resolverResult.toList ++ output r.completion :: inputs job)
      t fun _ => some (.ready rest t)

variable {fuel : Nat} {roots : List Val} {job : Job} {rest : List Job}
  {s t a b : State W} {r : ReactionResult W}

abbrev Matches (roots : List Val) (fuel : Nat) (x y : Cursor W) :=
  Equivalent (contract roots) (next fuel) (next fuel) x y

private theorem boundary {x y x' y' : Cursor W} {e f : Event} {vs ws : List Val}
    (h : Matches roots fuel x y)
    (l : next fuel x = .ask e vs s (fun _ => some x'))
    (right : next fuel y = .ask f ws t (fun _ => some y')) :
    e = f ∧ Visible (vs ++ roots) s t ∧ Matches roots fuel x' y' := by
  have base := h 0
  rw [At, l, right] at base
  cases base with
  | ask seen _ _ =>
    refine ⟨rfl, seen, fun n => ?_⟩
    have more := h (n + 1)
    rw [At, l, right] at more
    cases more with
    | ask _ _ resume =>
      obtain ⟨_, _, hx, hy, child⟩ := resume () trivial
      cases hx
      cases hy
      exact child

/-- Eliminate three deterministic acknowledgements. Both checkpoints and
both completion values are constrained, even when settlement appends jobs. -/
theorem advance (h : Matches roots fuel (.ready (job :: rest) s) (.ready (job :: rest) t))
    (left : stepExpectedJob fuel job s = .ok r a) :
    ∃ mid b, stepExpectedJob fuel job t = .ok ⟨r.completion, mid, r.resolverResult⟩ b ∧
      Visible (inputs job ++ roots) s t ∧
      Visible ((output r.completion :: inputs job) ++ roots) r.returned mid ∧
      Visible ((r.resolverResult.toList ++ output r.completion :: inputs job) ++ roots) a b ∧
      Matches roots fuel (.ready rest a) (.ready rest b) := by
  obtain ⟨_, initial, invoke⟩ := boundary h (by rw [next]) (by rw [next])
  have l := next.eq_3 (W := W) fuel job rest s
  rw [left] at l
  have layer := invoke 0
  rw [At, l, next] at layer
  cases right : stepExpectedJob fuel job t <;> rw [right] at layer
  case ok result b =>
    obtain ⟨eq, returned, settle⟩ := boundary invoke l (by rw [next, right])
    obtain ⟨answer, post, tail⟩ := boundary settle (by rw [next]) (by rw [next])
    have same := Event.returned.inj eq
    have settled := Event.settled.inj answer
    exact ⟨result.returned, b, by rw [same, settled], initial, returned, post, tail⟩
  all_goals cases layer

/-- Stop at a successful cut of the expected list. The remaining
acknowledgements still match, even if the next dispatch throws. -/
theorem afterPrefix {pre : List Job}
    (h : Matches roots fuel (.ready (pre ++ rest) s) (.ready (pre ++ rest) t))
    (left : runJobPrefix fuel pre s = .ok () a) :
    ∃ b, runJobPrefix fuel pre t = .ok () b ∧ Matches roots fuel (.ready rest a) (.ready rest b) := by
  induction pre generalizing s t with
  | nil =>
    cases left
    exact ⟨t, rfl, h⟩
  | cons head tail ih =>
    rw [runJobPrefix] at left
    obtain ⟨_, _, first, more⟩ := Res.bindM_ok left
    obtain ⟨_, _, right, _, _, _, remaining⟩ := advance h first
    obtain ⟨b, ran, matched⟩ := ih remaining more
    refine ⟨b, ?_, matched⟩
    simp only [runJobPrefix, right, Res.bindM]
    exact ran

/-- Locate an escaping throw at the same dispatch on both machines.
The real head may differ from the expectation. One more dispatch after
the successful prefix suffices, regardless of unused expectations. -/
theorem transfer_throw_at {pre : List Job} {x : State W} {v : Val}
    (h : Matches roots fuel (.ready (pre ++ job :: rest) s) (.ready (pre ++ job :: rest) t))
    (ran : runJobPrefix fuel pre s = .ok () x) (failed : stepJob fuel x = .throw v a) :
    v.engineError = false ∧ ∃ y b actual later,
      runJobPrefix fuel pre t = .ok () y ∧
      x.jobs.toList = actual :: later ∧ y.jobs.toList = actual :: later ∧
      stepJob fuel y = .throw v b ∧ Visible (v :: roots) a b ∧
      ∀ extra, drainJobs fuel (extra + (pre.length + 1)) s = .throw v a ∧
        drainJobs fuel (extra + (pre.length + 1)) t = .throw v b := by
  obtain ⟨y, other, remaining⟩ := afterPrefix h ran
  obtain ⟨_, initial, invoke⟩ := boundary remaining (by rw [next]) (by rw [next])
  have layer := invoke 0
  rw [At, next, (stepExpectedJob_throw_iff (job := job)).mpr failed, next] at layer
  cases checked : stepExpectedJob fuel job y <;> rw [checked] at layer
  case throw err b =>
    cases layer with
    | raised user seen =>
      have right := stepExpectedJob_throw_iff.mp checked
      obtain ⟨actual, later, fifo⟩ : ∃ actual later, x.jobs.toList = actual :: later := by
        cases q : x.jobs.toList with
        | nil => simp [stepJob, q] at failed
        | cons head tail => exact ⟨head, tail, rfl⟩
      refine ⟨user, y, b, actual, later, other, fifo, by rw [← initial.jobs, fifo],
        right, seen, fun extra => ?_⟩
      rw [Nat.add_comm pre.length 1, ← Nat.add_assoc, (runJobPrefix_sound ran).2,
        (runJobPrefix_sound other).2]
      constructor
      · rw [drainJobs, M.bind_apply, failed]
      · rw [drainJobs, M.bind_apply, right]
  all_goals cases layer

/-- Erase the intermediate acknowledgements. The resulting prefix outcomes
still satisfy the terminal observation rule, including the extra root for
a thrown value. A checker refusal cannot supply a terminal observation. -/
theorem terminal {jobs : List Job}
    (h : Matches roots fuel (.ready jobs s) (.ready jobs t)) :
    Layer (contract roots) (fun (_ _ : Cursor W) => True)
      (.finish (runJobPrefix fuel jobs s)) (.finish (runJobPrefix fuel jobs t)) := by
  induction jobs generalizing s t with
  | nil => exact h 0
  | cons job rest ih =>
    simp only [runJobPrefix]
    cases left : stepExpectedJob fuel job s
    case ok r a =>
      obtain ⟨_, _, right, _, _, _, tail⟩ := advance h left
      rw [right]
      exact ih tail
    all_goals
      obtain ⟨_, _, invoke⟩ := boundary h (by rw [next]) (by rw [next])
      have layer := invoke 0
      rw [At, next, left, next] at layer
      cases right : stepExpectedJob fuel job t <;> rw [right] at layer
      case ok => cases layer
      all_goals exact layer

/-- Transfer any successful prefix to the other machine. In particular,
the two post-states agree on pending work, captures and reported errors. -/
theorem transfer {jobs : List Job}
    (h : Matches roots fuel (.ready jobs s) (.ready jobs t))
    (left : runJobPrefix fuel jobs s = .ok () a) :
    ∃ b, runJobPrefix fuel jobs t = .ok () b ∧ Visible roots a b := by
  have layer := terminal h
  rw [left] at layer
  generalize runJobPrefix fuel jobs t = result at layer ⊢
  cases layer with
  | ok seen => exact ⟨_, rfl, seen⟩

/-- A matched prefix that emptied the queue gives a terminal observation
of both production drains exactly when dispatch can finish and no callback
exception was reported. The per-call fuel stays fixed. -/
theorem checkpoint_iff {jobs : List Job} (budget : Nat)
    (h : Matches roots fuel (.ready jobs s) (.ready jobs t))
    (left : runJobPrefix fuel jobs s = .ok () a) (empty : a.jobs = #[]) :
    Layer (contract roots) (fun (_ _ : Cursor W) => True)
      (.finish (drainJobs fuel budget s)) (.finish (drainJobs fuel budget t)) ↔
      jobs.length ≤ budget ∧ a.microtaskErrors = #[] := by
  by_cases enough : jobs.length ≤ budget
  · obtain ⟨b, right, seen⟩ := transfer h left
    rw [← Nat.sub_add_cancel enough, (runJobPrefix_sound left).2,
      (runJobPrefix_sound right).2, drainJobs_of_empty empty,
      drainJobs_of_empty (seen.jobs.symm.trans empty), Nat.sub_add_cancel enough]
    constructor
    · intro layer
      refine ⟨enough, ?_⟩
      by_cases clean : a.microtaskErrors = #[]
      · exact clean
      simp only [finishCheckpoint, Array.isEmpty_iff, clean, ↓reduceIte, unknown] at layer
      cases layer
    · rintro ⟨_, clean⟩
      rw [finishCheckpoint_ok_iff.mpr ⟨clean, rfl⟩,
        finishCheckpoint_ok_iff.mpr ⟨seen.microtaskErrors.symm.trans clean, rfl⟩]
      exact .ok seen
  · rw [runJobPrefix_short left (Nat.not_le.mp enough)]
    constructor
    · intro layer; cases layer
    · exact fun ok => (enough ok.1).elim

/-- If an exception escapes a matched prefix, both production drains
throw the same user value and preserve its reachable heap, the public
roots and pending work. The two final states can differ elsewhere. -/
theorem transfer_throw {jobs : List Job} {v : Val}
    (h : Matches roots fuel (.ready jobs s) (.ready jobs t))
    (left : runJobPrefix fuel jobs s = .throw v a) :
    v.engineError = false ∧ ∃ b, Visible (v :: roots) a b ∧
      ∀ extra, drainJobs fuel (extra + jobs.length) s = .throw v a ∧
        drainJobs fuel (extra + jobs.length) t = .throw v b := by
  obtain ⟨pre, expected, rest, mid, rfl, ran, failed⟩ := runJobPrefix_throw_iff.mp left
  obtain ⟨user, _, b, _, _, _, _, _, _, seen, drains⟩ := transfer_throw_at h ran failed
  refine ⟨user, b, seen, fun extra => ?_⟩
  rw [List.length_append, List.length_cons,
    show extra + (pre.length + (rest.length + 1)) = extra + rest.length + (pre.length + 1) by omega]
  exact drains (extra + rest.length)

theorem exhausted {jobs : List Job}
    (h : Matches roots fuel (.ready jobs s) (.ready jobs t))
    (left : runJobPrefix fuel jobs s = .ok () a) (pending : a.jobs ≠ #[]) :
    drainJobs fuel jobs.length s = .fuel ∧ drainJobs fuel jobs.length t = .fuel := by
  obtain ⟨b, right, seen⟩ := transfer h left
  exact ⟨(runJobPrefix_pending left pending).1,
    (runJobPrefix_pending right (seen.jobs ▸ pending)).1⟩

/-- Assemble a matching prefix from two concrete machine steps and a
matching continuation. The states themselves need not be equal. -/
theorem cons {mid : State W}
    (left : stepExpectedJob fuel job s = .ok r a)
    (right : stepExpectedJob fuel job t = .ok ⟨r.completion, mid, r.resolverResult⟩ b)
    (start : Visible (inputs job ++ roots) s t)
    (returned : Visible ((output r.completion :: inputs job) ++ roots) r.returned mid)
    (post : Visible ((r.resolverResult.toList ++ output r.completion :: inputs job) ++ roots) a b)
    (tail : Matches roots fuel (.ready rest a) (.ready rest b)) :
    Matches roots fuel (.ready (job :: rest) s) (.ready (job :: rest) t) := by
  apply Equivalent.of_layer
  simp only [next]
  refine .ask start ⟨(), trivial⟩ fun _ _ => ⟨_, _, rfl, rfl, ?_⟩
  apply Equivalent.of_layer
  simp only [next, left, right]
  refine .ask returned ⟨(), trivial⟩ fun _ _ => ⟨_, _, rfl, rfl, ?_⟩
  apply Equivalent.of_layer
  simp only [next]
  exact .ask post ⟨(), trivial⟩ fun _ _ => ⟨_, _, rfl, rfl, tail⟩

/-- Agreement at a successful graph checkpoint can seed all three phases
without requiring that every state be productive at arbitrary fuel. -/
theorem of_success {jobs : List Job} (roots : List Val)
    (ok : runJobPrefix fuel jobs s = .ok () a) :
    Matches roots fuel (.ready jobs s) (.ready jobs s) := by
  induction jobs generalizing s with
  | nil =>
    apply Equivalent.of_layer
    rw [next]
    exact .ok (.refl _ _)
  | cons job rest ih =>
    rw [runJobPrefix] at ok
    obtain ⟨_, _, checked, more⟩ := Res.bindM_ok ok
    exact cons checked checked (.refl _ _) (.refl _ _) (.refl _ _) (ih more)

/-- A throwing prefix matches itself precisely for user exceptions.
The dispatch that threw has no return or settlement acknowledgement. -/
theorem matches_throw_iff {jobs : List Job} {v : Val} (roots : List Val)
    (threw : runJobPrefix fuel jobs s = .throw v a) :
    Matches roots fuel (.ready jobs s) (.ready jobs s) ↔ v.engineError = false := by
  refine ⟨fun h => (transfer_throw h threw).1, fun user => ?_⟩
  induction jobs generalizing s with
  | nil => cases threw
  | cons job rest ih =>
    simp only [runJobPrefix] at threw
    cases checked : stepExpectedJob fuel job s <;> rw [checked] at threw
    case ok => exact cons checked checked (.refl _ _) (.refl _ _) (.refl _ _) (ih threw)
    case throw =>
      cases threw
      apply Equivalent.of_layer
      rw [next]
      refine .ask (.refl _ _) ⟨(), trivial⟩ fun _ _ => ⟨_, _, rfl, rfl, ?_⟩
      apply Equivalent.of_layer
      rw [next, checked]
      exact .raised user (.refl _ _)
    all_goals cases threw

theorem swapped {other : Job} {later : List Job} (different : job ≠ other)
    (left : s.jobs.toList = job :: other :: later) (right : t.jobs.toList = other :: job :: later) :
    ¬ Matches roots fuel (.ready (job :: rest) s) (.ready (job :: rest) t) := by
  intro h
  obtain ⟨_, seen, _⟩ := boundary h (by rw [next]) (by rw [next])
  rw [seen.jobs, right] at left
  exact different (List.cons.inj left.symm).1

open LinkedBehavior LinkedBehavior.JobObservation in
/-- Identical job records cannot hide a changed cell captured by queued work. -/
theorem different_capture {cell : Addr}
    (ls : Retained s (.cell cell)) (lt : Retained t (.cell cell))
    (different : s.cellAt cell ≠ t.cellAt cell) :
    ¬ Matches roots fuel (.ready (job :: rest) s) (.ready (job :: rest) t) := by
  intro h
  obtain ⟨_, seen, _⟩ := boundary h (by rw [next]) (by rw [next])
  have eq := congrFun seen.retained (.cell cell)
  simp only [retainedView, ls, lt, ↓reduceIte, content] at eq
  cases l : s.cellAt cell <;> cases r : t.cellAt cell <;>
    simp [l, r] at eq different <;> contradiction

end CoreJS.Machine.JobSimulation

end
