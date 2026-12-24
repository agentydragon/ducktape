module

public import Checker.Machine.Footprint.Interpreter
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! One proved footprint per linked statement, and the exchange law for two
statements whose footprints do not meet. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine HostFree

variable {s : State World.probe} {a b u : LinkedUnit}

/-- How a statement ends, with the region it leaves current. A throw keeps
the statement's own region; a completion returns to region zero. -/
@[expose] def ending {w : World} (exit : Except Val Flow) (id : Nat) (t : State w) : Res w Flow :=
  match exit with
  | .ok f => .ok f { t with region := 0 }
  | .error v => .throw v { t with region := id+1 }

/-- What one statement does from every state, of any world, that agrees with
the probe state `s` at `needs`. It writes and allocates exactly `edits`,
ends as `exit` says, and exhausts exactly the fuel bounds below `threshold`.
A statement that could consult the host has no summary. -/
structure Summary (s : State World.probe) (u : LinkedUnit) where
  needs : List Point
  edits : List Edit
  exit : Except Val Flow
  threshold : Nat
  runs : ∀ w (t : State w), Agree needs s t → FitsAll edits t ∧ ∀ fuel,
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) t =
      if fuel < threshold then .fuel else ending exit u.id (runAll edits t)

@[expose] def Summary.throws (x : Summary s u) : Bool := x.exit matches .error _

/-- Neither statement writes what the other reads or writes. -/
@[expose] def Summary.Independent (x : Summary s a) (y : Summary s b) : Prop :=
  Disjoint x.edits y.edits ∧ (∀ p ∈ y.needs, p ∉ writesAll x.edits) ∧ ∀ p ∈ x.needs, p ∉ writesAll y.edits

instance (x : Summary s a) (y : Summary s b) : Decidable (x.Independent y) :=
  inferInstanceAs (Decidable (_ ∧ _ ∧ _))

theorem Summary.runUnits (x : Summary s u) (normal : x.throws = false) {w : World} {t : State w}
    (agree : Agree x.needs s t) (us : List LinkedUnit) (fuel : Nat) :
    Machine.runUnits fuel (u :: us) t =
      if fuel < x.threshold then .fuel else Machine.runUnits fuel us { runAll x.edits t with region := 0 } := by
  have step := (x.runs w t agree).2 fuel
  obtain ⟨id, stmt, env⟩ := u
  change (CoreJS.inRegion id (Machine.execStmt fuel env stmt) >>= fun _ => Machine.runUnits fuel us) t = _
  change CoreJS.inRegion id (Machine.execStmt fuel env stmt) t = _ at step
  by_cases short : fuel < x.threshold
  · simp only [M.bind_apply, step, short, ↓reduceIte]
  · cases h : x.exit with
    | ok f => simp only [M.bind_apply, step, short, ↓reduceIte, h, ending]
    | error v => simp [Summary.throws, h] at normal

private theorem Summary.after (x : Summary s a) {ps : List Point} {w : World} {t : State w}
    (fits : FitsAll x.edits t) (away : ∀ p ∈ ps, p ∉ writesAll x.edits) (agree : Agree ps s t) :
    Agree ps s { runAll x.edits t with region := 0 } :=
  (agree_setRegion s.region 0 (s := s) (t := runAll x.edits t)).mpr fun p mem =>
    (frameAll fits (away p mem)).trans (agree p mem)

/-- Two independent statements that complete can run in either order from
any state that agrees with both summaries. The complete results are equal
at every fuel bound, including those that exhaust in only one of the rows. -/
theorem Summary.commute (x : Summary s a) (y : Summary s b) (completes : x.throws = false ∧ y.throws = false)
    (independent : x.Independent y) {w : World} {t : State w} (ax : Agree x.needs s t) (ay : Agree y.needs s t)
    (fuel : Nat) : Machine.runUnits fuel [a, b] t = Machine.runUnits fuel [b, a] t := by
  have fx := (x.runs w t ax).1
  have fy := (y.runs w t ay).1
  rw [x.runUnits completes.1 ax, y.runUnits completes.2 ay,
    y.runUnits completes.2 (x.after fx independent.2.1 ay),
    x.runUnits completes.1 (y.after fy independent.2.2 ax)]
  have same : runAll y.edits { runAll x.edits t with region := 0 } =
      runAll x.edits { runAll y.edits t with region := 0 } :=
    (runAll_setRegion _ _ _).trans <|
      (congrArg (fun t : State w => { t with region := 0 }) (commAll independent.1 fx fy)).trans
        (runAll_setRegion _ _ _).symm
  rw [same]
  by_cases hx : fuel < x.threshold <;> by_cases hy : fuel < y.threshold <;> simp only [hx, hy, ↓reduceIte]

/-! ## Finding a summary -/

/-- Work allowed for one evaluation, across all nested activations. -/
private def work := 5000

private def active (s : State World.probe) (u : LinkedUnit) : State World.probe := { s with region := u.id+1 }

private def attempt? (s : State World.probe) (u : LinkedUnit) (fuel : Nat) :
    Option (Run (active s u) (fun w => (Machine.execStmt fuel u.env u.stmt : M w Flow))) :=
  (statement? fuel u.env u.stmt (active s u)).run' work

/-- Bisect between a bound that exhausts and one that does not. This only
proposes a boundary; `summary?` checks both sides of it. -/
private def boundary (exhausts : Nat → Bool) : Nat → Nat → Nat → Nat
  | 0, low, _ => low
  | n+1, low, high =>
    if high ≤ low+1 then low
    else
      let mid := (low+high)/2
      if exhausts mid then boundary exhausts n mid high else boundary exhausts n low mid

/-- Try small bounds first: most statements finish within a few steps. -/
private def bounds := [16, 64, 256, 1024, 4096]

private def last? (s : State World.probe) (u : LinkedUnit) : (low : Nat) → List Nat → Option Nat
  | _, [] => none
  | low, high :: more => do
    let ran ← attempt? s u high
    if ran.outcome matches .fuel then last? s u high more
    else return boundary (fun n => ((attempt? s u n).any (·.outcome matches .fuel))) 16 low high

private theorem in_region {w : World} {m : M w Flow} (id : Nat) (t : State w) :
    CoreJS.inRegion id m t = match m { t with region := id+1 } with
      | .ok f u => .ok f { u with region := 0 }
      | r => r := by
  rw [inRegion_result]
  cases m { t with region := id+1 } <;> rfl

private theorem at_boundary {α : Type} {w : World} {run : Nat → Res w α} {k : Nat} {r : Res w α}
    (more : ∀ {i j}, i ≤ j → (run i).le (run j)) (short : run k = .fuel) (done : run (k+1) = r)
    (finished : r ≠ .fuel) (fuel : Nat) : run fuel = if fuel < k+1 then .fuel else r := by
  split
  · exact (more (i := fuel) (j := k) (by omega)).elim id (·.trans short)
  · rcases more (i := k+1) (j := fuel) (by omega) with h | h
    · exact (finished (done.symm.trans h)).elim
    · exact h.symm.trans done

/-- Follow a statement from `s` and keep what it reads and writes. `s` need
not be the state it later runs from: only `needs` has to agree there. -/
def summary? (s : State World.probe) (u : LinkedUnit) : Option (Summary s u) := do
  let k ← last? s u 0 bounds
  let short ← attempt? s u k
  let done ← attempt? s u (k+1)
  let ⟨exit, ended⟩ : { e : Except Val Flow // done.outcome = (match e with | .ok f => .ok f | .error v => .throw v) } ←
    match h : done.outcome with
    | .ok f => some ⟨.ok f, h⟩
    | .throw v => some ⟨.error v, h⟩
    | .fuel => none
  match low : short.outcome with
  | .fuel =>
    return ⟨merge short.reads done.reads, done.edits, exit, k+1, by
      intro w t agree
      have sub {ps} (h : ∀ p ∈ ps, p ∈ merge short.reads done.reads) :
          Agree ps (active s u) { t with region := u.id+1 } :=
        (agree_setRegion _ _).mpr (agree.mono h)
      have first := short.runs w { t with region := u.id+1 } rfl (sub fun p mem => mem_merge.mpr (.inl mem))
      have second := done.runs w { t with region := u.id+1 } rfl (sub fun p mem => mem_merge.mpr (.inr mem))
      refine ⟨(fitsAll_setRegion _).mp second.1, at_boundary (fun le => Suspending.unitStep_le le _ _ _ _) ?_ ?_ ?_⟩
      · rw [in_region, first.2, low]; rfl
      · rw [in_region, second.2, ended, runAll_setRegion]
        cases exit <;> rfl
      · cases exit <;> simp [ending]⟩
  | _ => none

end Debundle.Checker.Footprint
end
