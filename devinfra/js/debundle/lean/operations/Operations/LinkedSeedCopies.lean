module

public import Operations.GuardedSeedPair
public import Operations.MachineStartupEvidence
public import Operations.ScalarFrames
public import Operations.AlignedScalarRows

public section

namespace EsmSplit.Approaches.Operations.LinkedSeedCopies

open CoreJS GuardedSeed

private def seedModule (late : Bool) : Module :=
  ⟨"seed", if late then [⟨"left", []⟩] else [],
    [(0, .decl .const "s" (.bool true))], [("s", "s")]⟩
private def reader (name dest alias : String) (id : Nat) : Module :=
  ⟨name, [⟨"seed", [("s", alias)]⟩], [(id, .decl .var dest (.var alias))], [(dest, dest)]⟩

/-- The two normal layouts differ only in entry import order. In the negative
layout the provider also imports a reader, creating a cycle before initialization. -/
def program (rev late : Bool) : Program :=
  let names := if late then ["seed", "left", "right"] else if rev then ["right", "left"] else ["left", "right"]
  let imp (name : String) : Import := ⟨name,
    if name == "left" then [("x", "x")] else if name == "right" then [("y", "y")] else []⟩
  let exports := [("x", "x"), ("y", "y")]
  ⟨"entry", [⟨"entry", names.map imp, [], exports⟩, seedModule late,
    reader "left" "x" "a" 1, reader "right" "y" "b" 2]⟩

open CoreJS.LinkedBehavior

private def guard? {env x seed} (row : Row env x seed) (s : State World.probe) :
    Option (PLift (Guard row s (.bool true))) := do
  match hs : s.cellAt row.src, hd : s.cellAt row.dest with
  | some ⟨some (.bool true), false⟩, some ⟨some old, true⟩ => return ⟨⟨hs, old, hd⟩⟩
  | _, _ => none

private structure Both (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  eval : ∀ w d n, runUnits n us (linkState w d s) = runUnits n vs (linkState w d s)
  mach : ∀ w d n, Machine.runUnits n us (linkState w d s) = Machine.runUnits n vs (linkState w d s)

private def checkCut (s : State World.probe) (init : LinkedUnit) : (a b : LinkedUnit) →
    Except String (PLift (Both s [init, a, b] [init, b, a]))
  | (i, .decl .var x (.var p), e), (j, .decl .var y (.var q), f) => do
    let some write := ScalarFrames.Write.check? init | throw "expected literal producer"
    let some a := resolve? e x p | throw "unresolved first copy"
    let some b := resolve? f y q | throw "unresolved second copy"
    unless write.cell == a.src do throw "producer writes another cell"
    let .isTrue share := decEq a.src b.src | throw "different source cells"
    let .isFalse apart := decEq a.dest b.dest | throw "shared destination"
    let cut := {s.assign write.cell write.value with region := 0}
    let some ⟨ga⟩ := guard? a cut | throw "first copy guard failed"
    let some ⟨gb⟩ := guard? b cut | throw "second copy guard failed"
    return ⟨⟨by
      intro w d n
      have app := OrderedRows.append (runUnits n (W := w)) (execStmt n) (fun _ _ => rfl) rfl
      change runUnits n ([init] ++ [_, _]) (linkState w d s) = runUnits n ([init] ++ [_, _]) (linkState w d s)
      rw [app, app, M.bind_apply, M.bind_apply, write.evalStep]
      by_cases small : n < 2 <;> simp only [small, ↓reduceIte]
      exact GuardedSeedPair.evaluator (ga.forWorld w d) (gb.forWorld w d) share apart i j n, by
      intro w d n
      have app := OrderedRows.append (Machine.runUnits n (W := w)) (Machine.execStmt n) (fun _ _ => rfl) rfl
      change Machine.runUnits n ([init] ++ [_, _]) (linkState w d s) = Machine.runUnits n ([init] ++ [_, _]) (linkState w d s)
      rw [app, app, M.bind_apply, M.bind_apply, write.machineStep]
      by_cases small : n < 4 <;> simp only [small, ↓reduceIte]
      exact GuardedSeedPair.machine (ga.forWorld w d) (gb.forWorld w d) share apart i j n⟩⟩
  | _, _ => throw "expected two copies"

/-- Complete results for any common world, display, and fuel bound. -/
structure Certificate (p q : Program) : Prop where
  evaluator : ∀ w d n, runProgram w d n p = runProgram w d n q
  checkpoint : ∀ w d n, beforeJobs w d n p = beforeJobs w d n q

theorem Certificate.machine (c : Certificate p q) (w : World) (d : Display) (n : Nat) :
    Machine.runProgram w d n p = Machine.runProgram w d n q :=
  MachineCheckpoint.transfer (c.checkpoint w d n)

/-- A normal source run supplies both the admission and the drain at this bound. -/
def Certificate.startup (c : Certificate p q) (target : CheckedLink q w d)
    (src : MachineStartup.Evidence ps p w d n) :
    { dst : MachineStartup.Evidence ps q w d n //
      dst.evaluated = src.evaluated ∧ dst.final = src.final } :=
  ⟨MachineStartup.carry src target (c.checkpoint w d n), rfl, rfl⟩

/-- Check the common initial store of the two linked programs and
derive the guards from the literal producer’s post-state. IDs 0, 1 and 2
select this three-row example; the binding addresses come from the linker. -/
def certifyPair (pair : CheckedProbePair p q) : Except String (PLift (Certificate p q)) := do
  let ⟨align⟩ ← AlignedScalarRows.check pair
  let row := AlignedScalarRows.row pair
  let .isTrue l := decEq (AlignedScalarRows.source pair) [0, 1, 2] | throw "producer not first in source"
  let .isTrue r := decEq (AlignedScalarRows.target pair) [0, 2, 1] | throw "candidate is not the swap"
  let ⟨ex⟩ ← checkCut pair.before.ready (row 0) (row 1) (row 2)
  return ⟨⟨by
    intro w d n
    simp only [runProgram, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← align.ready]
    apply (congrFun (align.left.eval n) _).trans
    refine Eq.trans ?_ (congrFun (align.right.eval n) _).symm
    change runUnits n ((AlignedScalarRows.source pair).map row) _ = runUnits n ((AlignedScalarRows.target pair).map row) _
    rw [l, r]
    exact ex.eval w d n, by
    intro w d n
    simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← align.ready]
    apply (align.left.machine n _).trans
    refine Eq.trans ?_ (align.right.machine n _).symm
    change Machine.runUnits n ((AlignedScalarRows.source pair).map row) _ = Machine.runUnits n ((AlignedScalarRows.target pair).map row) _
    rw [l, r]
    exact ex.mach w d n⟩⟩

def certify (p q : Program) : Except String (PLift (Certificate p q)) := do
  certifyPair (← checkProbePair p q)

end EsmSplit.Approaches.Operations.LinkedSeedCopies

end
