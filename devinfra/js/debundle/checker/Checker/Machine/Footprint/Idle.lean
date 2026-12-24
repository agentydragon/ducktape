module

public import Checker.Machine.Footprint.Known
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! A statement that changes nothing, next to one that may call the host.

The row must be idle where the peer starts and again where it returns. The
peer then runs from the same state in both orders, so whatever it shows to the
host or to a callback in between is the same too. Only the budgets can still
tell the orders apart: a peer that throws before the row could have finished
gives a throw in one order and exhaustion in the other. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {ps : List HostPromise} {ready s : State World.probe} {pre : List LinkedUnit} {row peer u : LinkedUnit} {w : World}

/-- Everything that decides whether these edits change a state. -/
def Summary.points (x : Summary s u) : List Point :=
  x.needs ++ writesAll x.edits ++ (writesAll x.edits).flatMap (beforeAll x.edits)

private theorem Summary.idle (x : Summary s u) (normal : x.throws = false)
    (same : ∀ p ∈ writesAll x.edits, p.view (runAll x.edits s) = p.view s) {σ : Valuation} {t : State w}
    (agree : Agree σ x.points s t) (host : Answered x.points t) (root : t.region = 0) (us : List LinkedUnit) (fuel : Nat) :
    Machine.runUnits fuel (u :: us) t = if fuel < x.threshold then .fuel else Machine.runUnits fuel us t := by
  have needs : ∀ p ∈ x.needs, p ∈ x.points := fun p mem => by simp [points, mem]
  have fits := (x.runs w σ t (agree.mono needs)).1
  have still : runAll (fillAll σ x.edits) t = t := runAll_ext (fs := []) fun p => by
    by_cases written : p ∈ writesAll x.edits
    · refine (agreesAll x.fits fits fun q mem => agree q ?_).trans ?_
      · exact List.mem_append_right _ (List.mem_flatMap.mpr ⟨p, written, mem⟩)
      · rw [same p written]
        exact (agree p (by simp [points, written])).symm
    · exact frameAll fits (by rwa [writesAll_fill])
  rw [x.runUnits normal (agree.mono needs) (host.mono needs), still, ← root]

/-- No run of the prefix that completes within `bound` lets `u` finish. -/
private def Known.exhausts? (k : Known ps ready pre) (u : LinkedUnit) (bound : Nat) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel (t : State w),
      Machine.runUnits fuel pre (linkState w d ready) = .ok () t → fuel ≤ bound → Machine.runUnits fuel [u] t = .fuel)) := do
  let run ← (statement? k.answers bound u.env u.stmt { k.state with region := u.id+1 }).run' (5000 + bound)
  match short : run.outcome with
  | .fuel =>
    if held : k.covers run.reads = true then
      return ⟨k.uses run.reads, ⟨fun w hw d fuel t ran low => by
        obtain ⟨σ, agree, host⟩ := k.agree held hw ran
        have step := (run.runs w σ { t with region := u.id+1 } rfl ((agree_setRegion _ _).mpr agree)).2 (host.world rfl)
        rw [short] at step
        have full : CoreJS.inRegion u.id (Machine.execStmt bound u.env u.stmt) t = .fuel := by
          rw [inRegion_result, step]; rfl
        have less := Suspending.unitStep_fuel_of_le low full
        obtain ⟨id, stmt, env⟩ := u
        change (CoreJS.inRegion id (Machine.execStmt fuel env stmt) >>= fun _ => Machine.runUnits fuel []) t = _
        rw [M.bind_apply, less]⟩⟩
    else none
  | _ => none

/-- A prefix with a statement that needs more than `bound` steps never
completes within `bound`. The first such statement decides. -/
private def Known.outlasts? {done : List LinkedUnit} (k : Known ps ready done) (bound : Nat) : (us : List LinkedUnit) →
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel (t : State w),
      Machine.runUnits fuel (done ++ us) (linkState w d ready) = .ok () t → bound < fuel))
  | [] => none
  | u :: us =>
    match k.exhausts? u bound with
    | some ⟨used, ⟨short⟩⟩ => some ⟨used, ⟨fun w hw d fuel t ran => by
        rw [MachineExchange.append] at ran
        obtain ⟨_, mid, first, rest⟩ := bind_ok ran
        rw [show u :: us = [u] ++ us from rfl, MachineExchange.append] at rest
        obtain ⟨_, _, last, _⟩ := bind_ok rest
        by_cases low : fuel ≤ bound
        · rw [short w hw d fuel mid first low] at last; cases last
        · omega⟩⟩
    | none => ((k.step u).outlasts? bound us).map fun ⟨used, ⟨long⟩⟩ =>
      ⟨used, ⟨fun w hw d fuel t ran => long w hw d fuel t (by rwa [List.append_assoc])⟩⟩

private theorem returns_root {us : List LinkedUnit} {fuel : Nat} {s t : State w} (root : s.region = 0)
    (ran : Machine.runUnits fuel us s = .ok () t) : t.region = 0 := by
  induction us generalizing s with
  | nil => cases ran; exact root
  | cons u us ih =>
    obtain ⟨_, mid, first, rest⟩ := bind_ok ran
    obtain ⟨v, _, rfl⟩ := inRegion_ok_state first
    exact ih rfl rest

/-- Exchange an idle row with any peer, at every budget and outcome. `low` is
about budgets below the row's own: there the peer must not throw or stop. -/
theorem idleAcross (x : Summary s row) (normal : x.throws = false)
    (same : ∀ p ∈ writesAll x.edits, p.view (runAll x.edits s) = p.view s) {σ : Valuation} {mid : State w} {fuel : Nat}
    (before : Agree σ x.points s mid) (host : Answered x.points mid) (root : mid.region = 0)
    (after : ∀ t, Machine.runUnits fuel [peer] mid = .ok () t → ∃ σ, Agree σ x.points s t ∧ Answered x.points t)
    (low : fuel < x.threshold → Machine.runUnits fuel [peer] mid = .fuel) :
    Machine.runUnits fuel [row, peer] mid = Machine.runUnits fuel [peer, row] mid := by
  rw [x.idle normal same before host root, show [peer, row] = [peer] ++ [row] from rfl, MachineExchange.append, M.bind_apply]
  cases ran : Machine.runUnits fuel [peer] mid with
  | ok v t =>
    obtain ⟨σ, agree, host⟩ := after t ran
    change _ = Machine.runUnits fuel [row] t
    rw [x.idle normal same agree host (returns_root root ran)]
    rfl
  | _ =>
    split
    · rename_i short; rw [low short] at ran <;> cases ran
    · rfl

/-- The checks use only the row's summary and what is known of the states
around the peer. `Known.step` decides what the peer keeps; equality with the
state before it rejects a peer whose own summary writes another value. -/
def Known.idle? (k : Known ps ready pre) (row peer : LinkedUnit) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel (mid : State w),
      Machine.runUnits fuel pre (linkState w d ready) = .ok () mid →
        Machine.runUnits fuel [row, peer] mid = Machine.runUnits fuel [peer, row] mid)) := do
  let x ← summary? k.answers k.state row
  let ⟨same⟩ ← agree? k.state (runAll x.edits k.state) (writesAll x.edits)
  let next := k.step peer
  let ⟨kept⟩ ← agree? k.state next.state x.points
  if ok : (x.throws = false ∧ ready.region = 0) ∧ k.covers x.points = true ∧ next.covers x.points = true then
    let ⟨used, ⟨low⟩⟩ : (used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel (mid : State w),
        Machine.runUnits fuel pre (linkState w d ready) = .ok () mid → fuel < x.threshold →
          Machine.runUnits fuel [peer] mid = .fuel) ←
      match k.exhausts? peer (x.threshold-1) with
      | some ⟨used, ⟨short⟩⟩ => some ⟨used, ⟨fun w hw d fuel mid ran low => short w hw d fuel mid ran (by omega)⟩⟩
      | none => ((Known.start ps ready).outlasts? (x.threshold-1) pre).map fun ⟨used, ⟨long⟩⟩ =>
        ⟨used, ⟨fun w hw d fuel mid ran low => by have := long w hw d fuel mid ran; omega⟩⟩
    return ⟨k.uses x.points || next.uses x.points || used, ⟨fun w hw d fuel mid ran => by
      obtain ⟨σ, before, host⟩ := k.agree ok.2.1 (fun h => hw (by simp [h])) ran
      refine idleAcross x ok.1.1 same before host (returns_root (s := linkState w d ready) ok.1.2 ran) ?_
        (low w (fun h => hw (by simp [h])) d fuel mid ran)
      intro t last
      have both : Machine.runUnits fuel (pre ++ [peer]) (linkState w d ready) = .ok () t := by
        rw [MachineExchange.append, M.bind_apply, ran]; exact last
      obtain ⟨σ, agree, host⟩ := next.agree ok.2.2 (fun h => hw (by simp [h])) both
      exact ⟨σ, fun p mem => (agree p mem).trans (congrArg (View.fill σ) (kept p mem)), host⟩⟩⟩
  else none

end Debundle.Checker.Footprint
end
