module

public import Checker.Footprint.Known
public import CoreJS.Preserve.Fuel

public section

/-! Stages 1 and 2: follow statements and compare where two orders end.

An `Effect` is what a list of statements does from one known state: the points
it reads, the edits it makes and whether it throws. It covers every statement the interpreter follows, whatever its
form. Two effects coincide if they leave the same memory. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine CoreJS.Machine.Suspending Debundle.Checker Debundle.Checker.Footprint

variable {s : Probe} {us vs : List LinkedUnit} {u : LinkedUnit}

/-- A list ends normally, or with a thrown value in the region that threw it. -/
@[expose] def finish {w : World} (stop : Option (Val × Nat)) (t : State w) : Res w Unit :=
  match stop with
  | none => .ok () t
  | some (v, r) => .throw v { t with region := r }

/-- What `us` does from every state between statements, of any world, that
agrees with `s` at `needs` and gives the answers listed there. -/
structure Effect (s : Probe) (us : List LinkedUnit) where
  needs : List Point
  edits : List Edit
  /-- The state after `edits`, kept so that each statement costs only its own edits. -/
  now : Probe
  now_eq : now.state = runAll edits s.state
  stop : Option (Val × Nat)
  runs : ∀ w σ (t : State w), t.region = 0 → Agree σ needs s.state t → FitsAll (fillAll σ edits) t ∧ (Answered needs t →
    UnitsEnd us t (finish stop (runAll (fillAll σ edits) t)))

def Effect.nil (s : Probe) : Effect s [] :=
  ⟨[], [], s, rfl, none, fun _ _ _ _ _ => ⟨trivial, fun _ => ⟨0, rfl, nofun⟩⟩⟩

theorem Effect.nil_needs (s : Probe) : (Effect.nil s).needs = [] := by rfl

theorem Effect.fits (x : Effect s us) (root : s.region = 0) : FitsAll x.edits s.state := by
  have := (x.runs _ Valuation.identity s.state root (.refl _ _)).1
  rwa [fillAll_same] at this

private theorem finish_ne {w : World} (stop : Option (Val × Nat)) (t : State w) : finish stop t ≠ .fuel := by
  rcases stop with _ | ⟨_, _⟩ <;> nofun

private theorem single (x : Summary s u) {w : World} {σ : Valuation} {t : State w} (root : t.region = 0)
    (agree : Agree σ x.needs s.state t) (host : Answered x.needs t) :
    UnitsEnd [u] t (finish (match x.exit with | .ok _ => none | .error v => some (v, u.id+1)) (runAll (fillAll σ x.edits) t)) := by
  obtain ⟨fuel, step⟩ := (x.runs w σ t agree).2 host
  have kept : (runAll (fillAll σ x.edits) t).region = 0 := (runAll_region _ _).trans root
  refine ⟨fuel, ?_, finish_ne _ _⟩
  obtain ⟨id, stmt, env⟩ := u
  change (CoreJS.inRegion id (Machine.execStmt fuel env stmt) >>= fun _ => Machine.runUnits fuel []) t = _
  change CoreJS.inRegion id (Machine.execStmt fuel env stmt) t = _ at step
  cases h : x.exit with
  | error v => simp only [M.bind_apply, step, h, ending, finish]
  | ok f =>
    simp only [M.bind_apply, step, h, ending, finish]
    exact congrArg (Res.ok ()) (by rw [← kept])

/-- One list after another ends as the second does, if the first ends normally. -/
theorem _root_.CoreJS.Machine.Suspending.UnitsEnd.append {w : World} {s mid : State w} {r : Res w Unit} (first : UnitsEnd us s (.ok () mid)) (last : UnitsEnd vs mid r) :
    UnitsEnd (us ++ vs) s r := by
  obtain ⟨n, a⟩ := first.at_least
  obtain ⟨m, b⟩ := last.at_least
  obtain ⟨_, _, nf⟩ := last
  exact ⟨max n m, by rw [MachineExchange.append, M.bind_apply, a _ (Nat.le_max_left ..)]; exact b _ (Nat.le_max_right ..), nf⟩

theorem _root_.CoreJS.Machine.Suspending.UnitsEnd.append_throw {w : World} {s mid : State w} {v : Val} (first : UnitsEnd us s (.throw v mid)) (vs : List LinkedUnit) :
    UnitsEnd (us ++ vs) s (.throw v mid) := by
  obtain ⟨n, a, _⟩ := first
  exact ⟨n, by rw [MachineExchange.append, M.bind_apply, a], nofun⟩

/-- The needs of a statement that runs after `x`, seen from where `x` starts. -/
@[expose] def Effect.before (x : Effect s us) (needs : List Point) : List Point := needs.flatMap (beforeAll x.edits)

/-- Follow one more statement. -/
def Effect.append (x : Effect s us) (root : s.region = 0) (going : x.stop = none) (y : Summary x.now u) : Effect s (us ++ [u]) :=
  ⟨x.needs ++ x.before y.needs, x.edits ++ y.edits, x.now.runAll y.edits,
    ((x.now.runAll_state _).trans (congrArg (runAll y.edits) x.now_eq)).trans (runAll_append _ _ _).symm,
    (match y.exit with | .ok _ => none | .error v => some (v, u.id+1)), fun w σ t root' agree => by
      obtain ⟨fits, run⟩ := x.runs w σ t root' (agree.mono fun p mem => List.mem_append_left _ mem)
      have reached : Agree σ y.needs x.now.state (runAll (fillAll σ x.edits) t) := by
        exact fun p mem => (agreesAll (x.fits root) fits fun q inner =>
          agree q (List.mem_append_right _ (List.mem_flatMap.mpr ⟨p, mem, inner⟩))).trans
            (congrArg (fun now => (p.view now).fill σ) x.now_eq.symm)
      rw [fillAll_append]
      refine ⟨fitsAll_append.mpr ⟨fits, (y.runs w σ _ reached).1⟩, fun host => ?_⟩
      have first := run (host.mono fun p mem => List.mem_append_left _ mem)
      rw [going] at first
      rw [runAll_append]
      exact first.append (single y ((runAll_region _ _).trans root') reached
        (Answered.after (host.mono fun p mem => List.mem_append_right _ mem)))⟩

theorem Effect.append_needs (x : Effect s us) (root : s.region = 0) (going : x.stop = none) (y : Summary x.now u) :
    (x.append root going y).needs = x.needs ++ x.before y.needs := by rfl

/-- An effect holds at any other state that agrees with its needs. -/
def Effect.move? (x : Effect s us) (t : Probe) : Option { y : Effect t us // y.needs = x.needs } := do
  let ⟨same⟩ ← agree? s t x.needs
  return ⟨⟨x.needs, x.edits, t.runAll x.edits, t.runAll_state _, x.stop, fun w σ r root agree => x.runs w σ r root fun p mem =>
    (agree p mem).trans (congrArg (View.fill σ) (same p mem))⟩, rfl⟩

/-! ## Comparing two effects -/

/-- Both effects leave the same memory from every state that agrees with `s` at
`needs`, which include the needs of both. -/
structure SameEffect (x : Effect s us) (y : Effect s vs) where
  needs : List Point
  left : ∀ p ∈ x.needs, p ∈ needs
  right : ∀ p ∈ y.needs, p ∈ needs
  same : ∀ w σ (t : State w), t.region = 0 → Agree σ needs s.state t →
    runAll (fillAll σ x.edits) t = runAll (fillAll σ y.edits) t

/-- Compare the points either effect writes. The effects may make different
edits, in any order, and of different statements. -/
def coincide (x : Effect s us) (y : Effect s vs) (root : s.region = 0) : Except Point (SameEffect x y) :=
  let points := merge (merge [] (writesAll x.edits)) (writesAll y.edits)
  match agree? x.now y.now points with
  | some ⟨same⟩ => .ok ⟨x.needs ++ y.needs ++ inputs x.edits y.edits points,
      fun p mem => by simp [mem], fun p mem => by simp [mem], fun w σ t root' agree =>
      sameEffect (ps := points) (fun p mem => by simpa [points, mem_merge] using mem) (x.fits root) (y.fits root)
        (x.runs w σ t root' (agree.mono fun p mem => by simp [mem])).1
        (y.runs w σ t root' (agree.mono fun p mem => by simp [mem])).1
        (by rw [← x.now_eq, ← y.now_eq]; exact same) (agree.mono fun p mem => List.mem_append_right _ mem)⟩
  | none => .error ((points.find? fun p => (agree? x.now y.now [p]).isNone).getD (.bindingCount 0))

/-! ## What a statement reads before the checker loses it -/

/-- The points read in the longest run of at most 64 steps that the interpreter follows. This only serves reports. -/
def readsBefore (answers : Answers) (s : Probe) (u : LinkedUnit) : List Point :=
  search 0 65 7 []
where
  search (low high : Nat) : Nat → List Point → List Point
    | 0, found => found
    | n+1, found =>
      if high ≤ low+1 then found else
      let mid := (low+high)/2
      match (statement? answers mid u.env u.stmt (s.enter (u.id+1))).run' (1000 + mid) with
      | some a => search mid high n a.reads
      | none => search low mid n found

end Debundle.Checker.Relational
end
