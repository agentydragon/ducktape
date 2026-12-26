module

public import Checker.Machine.Footprint.Known
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! Stages 1 and 2: follow statements and compare where two orders end.

An `Effect` is what a list of statements does from one known state: the points
it reads, the edits it makes, whether it throws, and the least fuel that lets
it finish. It covers every statement the interpreter follows, whatever its
form. Two effects coincide if they leave the same memory. -/

namespace Debundle.Checker.Relational

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine Debundle.Checker Debundle.Checker.Footprint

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
  threshold : Nat
  runs : ∀ w σ (t : State w), t.region = 0 → Agree σ needs s.state t → FitsAll (fillAll σ edits) t ∧ (Answered needs t →
    ∀ fuel, Machine.runUnits fuel us t =
      if fuel < threshold then .fuel else finish stop (runAll (fillAll σ edits) t))

def Effect.nil (s : Probe) : Effect s [] :=
  ⟨[], [], s, rfl, none, 0, fun _ _ _ _ _ => ⟨trivial, fun _ _ => rfl⟩⟩

theorem Effect.nil_needs (s : Probe) : (Effect.nil s).needs = [] := by rfl

theorem Effect.fits (x : Effect s us) (root : s.region = 0) : FitsAll x.edits s.state := by
  have := (x.runs _ Val.host s.state root (.refl _ _)).1
  rwa [fillAll_same] at this

private theorem single (x : Summary s u) {w : World} {σ : Valuation} {t : State w} (root : t.region = 0)
    (agree : Agree σ x.needs s.state t) (host : Answered x.needs t) (fuel : Nat) :
    Machine.runUnits fuel [u] t = if fuel < x.threshold then .fuel else
      finish (match x.exit with | .ok _ => none | .error v => some (v, u.id+1)) (runAll (fillAll σ x.edits) t) := by
  have step := (x.runs w σ t agree).2 host fuel
  have kept : (runAll (fillAll σ x.edits) t).region = 0 := (runAll_region _ _).trans root
  obtain ⟨id, stmt, env⟩ := u
  change (CoreJS.inRegion id (Machine.execStmt fuel env stmt) >>= fun _ => Machine.runUnits fuel []) t = _
  change CoreJS.inRegion id (Machine.execStmt fuel env stmt) t = _ at step
  by_cases short : fuel < x.threshold
  · simp only [M.bind_apply, step, short, ↓reduceIte]
  · cases h : x.exit with
    | error v => simp only [M.bind_apply, step, short, ↓reduceIte, h, ending, finish]
    | ok f =>
      simp only [M.bind_apply, step, short, ↓reduceIte, h, ending, finish]
      exact congrArg (Res.ok ()) (by rw [← kept])

/-- The needs of a statement that runs after `x`, seen from where `x` starts. -/
@[expose] def Effect.before (x : Effect s us) (needs : List Point) : List Point := needs.flatMap (beforeAll x.edits)

/-- Follow one more statement. -/
def Effect.append (x : Effect s us) (root : s.region = 0) (going : x.stop = none) (y : Summary x.now u) : Effect s (us ++ [u]) :=
  ⟨x.needs ++ x.before y.needs, x.edits ++ y.edits, x.now.runAll y.edits,
    ((x.now.runAll_state _).trans (congrArg (runAll y.edits) x.now_eq)).trans (runAll_append _ _ _).symm,
    (match y.exit with | .ok _ => none | .error v => some (v, u.id+1)), max x.threshold y.threshold, fun w σ t root' agree => by
      obtain ⟨fits, run⟩ := x.runs w σ t root' (agree.mono fun p mem => List.mem_append_left _ mem)
      have reached : Agree σ y.needs x.now.state (runAll (fillAll σ x.edits) t) := by
        exact fun p mem => (agreesAll (x.fits root) fits fun q inner =>
          agree q (List.mem_append_right _ (List.mem_flatMap.mpr ⟨p, mem, inner⟩))).trans
            (congrArg (fun now => (p.view now).fill σ) x.now_eq.symm)
      rw [fillAll_append]
      refine ⟨fitsAll_append.mpr ⟨fits, (y.runs w σ _ reached).1⟩, fun host fuel => ?_⟩
      rw [MachineExchange.append, M.bind_apply, run (host.mono fun p mem => List.mem_append_left _ mem) fuel, going]
      by_cases short : fuel < x.threshold
      · simp only [short, ↓reduceIte, show fuel < max x.threshold y.threshold by omega]
      · simp only [short, ↓reduceIte, finish]
        rw [single y ((runAll_region _ _).trans root') reached
          (Answered.after (host.mono fun p mem => List.mem_append_right _ mem)) fuel, runAll_append]
        simp only [show (fuel < max x.threshold y.threshold) ↔ fuel < y.threshold by omega]; rfl⟩

theorem Effect.append_needs (x : Effect s us) (root : s.region = 0) (going : x.stop = none) (y : Summary x.now u) :
    (x.append root going y).needs = x.needs ++ x.before y.needs := by rfl

/-- An effect holds at any other state that agrees with its needs. -/
def Effect.move? (x : Effect s us) (t : Probe) : Option { y : Effect t us // y.needs = x.needs } := do
  let ⟨same⟩ ← agree? s t x.needs
  return ⟨⟨x.needs, x.edits, t.runAll x.edits, t.runAll_state _, x.stop, x.threshold, fun w σ r root agree => x.runs w σ r root fun p mem =>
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

/-! ## The least fuel of an unknown statement -/

/-- Below `bound` the statement runs out of fuel. This holds even if it calls
the host later, so it bounds the fuel of a run that got past it. -/
structure Early (s : Probe) (u : LinkedUnit) where
  needs : List Point
  bound : Nat
  runs : ∀ w σ (t : State w), Agree σ needs s.state t → Answered needs t → ∀ fuel, fuel < bound →
    ∀ us, Machine.runUnits fuel (u :: us) t = .fuel

private def early? (answers : Answers) (s : Probe) (u : LinkedUnit) (fuel : Nat) : Option (Early s u) := do
  let a ← (statement? answers fuel u.env u.stmt (s.enter (u.id+1))).run' (1000 + fuel)
  match out : a.outcome with
  | .fuel =>
    return ⟨a.reads, fuel+1, fun w σ t agree host less le us => by
      have ran := (a.runs w σ { t with region := u.id+1 } rfl ((agree_setRegion _ _).mpr agree)).2 (host.world rfl)
      have short : CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) t = .fuel := by
        rw [inRegion_result, ran, out]; rfl
      obtain ⟨id, stmt, env⟩ := u
      change (CoreJS.inRegion id (Machine.execStmt less env stmt) >>= fun _ => Machine.runUnits less us) t = _
      rw [M.bind_apply, Suspending.unitStep_fuel_of_le (Nat.le_of_lt_succ le) short]⟩
  | _ => none

/-- The largest bound up to 65, or 0 if it is at most `floor`, which the caller knows already. One run then
settles most statements: they reach the host or finish within a few steps. The search doubles the fuel until
the statement no longer runs out, and then bisects. A lower bound than the exact one is sound, and at worst
refuses a pair. -/
def early (answers : Answers) (s : Probe) (u : LinkedUnit) (floor : Nat) : Early s u :=
  if 64 < floor then none else
  match early? answers s u floor with
  | .none => none
  | some first => double first floor 7
where
  none : Early s u := ⟨[], 0, fun _ _ _ _ _ _ less => absurd less (Nat.not_lt_zero _)⟩
  /-- `last` comes from a run with fuel `low`. -/
  double (last : Early s u) (low : Nat) : Nat → Early s u
    | 0 => last
    | n+1 =>
      let fuel := min 64 (max 1 (2 * low))
      if fuel ≤ low then last else
      match early? answers s u fuel with
      | some next => double next fuel n
      | .none => bisect last low fuel 6
  bisect (last : Early s u) (low high : Nat) : Nat → Early s u
    | 0 => last
    | n+1 =>
      if high ≤ low+1 then last else
      let mid := (low+high)/2
      match early? answers s u mid with
      | some next => bisect next mid high n
      | .none => bisect last low mid n

end Debundle.Checker.Relational
end
