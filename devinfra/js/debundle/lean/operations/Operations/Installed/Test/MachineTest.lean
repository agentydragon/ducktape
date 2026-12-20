module

import Operations.Installed.Exact
import Operations.Ordered.Placement
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private theorem publicEntry {p q : Program} (pair : CheckedProbePair p q) (owner : CoreJS.Module)
    (same : EntryExports.resolve owner.name pair.before.linked =
      EntryExports.resolve owner.name pair.after.linked) :
    PreservesPublicExports [owner] p q := by
  intro w d before after original member cells found
  obtain rfl := List.mem_singleton.mp member
  have left := (Res.ok.inj (before.equation.symm.trans (link_from_probe pair.before w d))).1
  have right := (Res.ok.inj (after.equation.symm.trans (link_from_probe pair.after w d))).1
  exact ⟨cells, by rwa [right, ← same, ← left], .refl _⟩

-- Reuse that same completion to recover the pause. The client asks for
-- the source address of "result" before any pending jobs have run.
private theorem observed {p q : Program} {w : World} {n : Nat}
    (pair : CheckedProbePair p q) (owner : CoreJS.Module)
    (receipt : InstalledExact [] [owner] p q) (source : StartupCompletes [] p [] w n)
    {cell} (resolved : EntryExports.resolve owner.name pair.before.linked = .ok [("result", cell)]) :
    ∃ paused, CheckpointObservation (pair.after.forWorld w []) owner.name n paused
      (fun lookup _ => lookup "result" = some cell) := by
  obtain ⟨admitted, final, normal⟩ := source
  rw [MachineCheckpoint.finish] at normal
  obtain ⟨⟨⟩, paused, hit, _⟩ := Res.bindM_ok normal
  exact ⟨paused, receipt.observe admitted (pair.before.forWorld w []) (pair.after.forWorld w [])
    (owner := owner) (by simp) ⟨hit, [("result", cell)], resolved, by simp, by simp⟩⟩

-- Swap an inert declaration past an exported initializer. Run only the
-- source; transfer its normal startup using the saved ordered witness.
public def main : IO Unit := do
  let active : Nat × Stmt := (0, .decl .const "marker" (.num 5))
  let idle : Nat × Stmt := (1, .varDecl "idle")
  let entry : CoreJS.Module := ⟨"entry", [], [active, idle], [("result", "marker")]⟩
  let p : Program := ⟨"entry", [entry]⟩
  let q : Program := ⟨"entry", [{entry with body := [idle, active]}]⟩
  let pair ← IO.ofExcept (checkProbePair p q)
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw (IO.userError "ready states differ")
  let saved ← IO.ofExcept ((checkOrderedPlacement pair (OrderedMachine.scheduleRows pair) ready false).mapError
    (·.reason))
  let some ⟨ev⟩ := saved.machine | throw (IO.userError "missing ordered machine witness")
  let .isTrue start := decEq (OrderedMachine.sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked)) true
    | throw (IO.userError "first tick differs")
  have machine : MachineFamily.CheckedFor (HostPromise.Worlds []) p q :=
    ⟨saved.links.sameExports, fun w _ d n => ev.before pair n (fun _ => start) w d⟩
  match left : EntryExports.resolve entry.name pair.before.linked,
        right : EntryExports.resolve entry.name pair.after.linked with
  | .ok [("result", cell)], .ok b =>
    let .isTrue same := decEq [("result", cell)] b | throw (IO.userError "changed public cells")
    have receipt : InstalledExact [] [entry] p q :=
      ⟨machine, publicEntry pair entry (by rw [left, right, same])⟩
    let ⟨source⟩ ← IO.ofExcept (ReferenceRun.of pair.before []).certificate
    have _started := receipt.startup source
    have _cell := observed pair entry receipt source left
    pure ()
  | _, _ => throw (IO.userError "expected one export named result")
