module

import Operations.SeededSchedule
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.ReadOnceWorld

open CoreJS EsmSplit.Approaches.Operations

private def exampleProgram (rev wrong : Bool) : Program :=
  let names := if rev then ["z", "x", "y"] else ["x", "y", "z"]
  let entry : Module := ⟨"entry", names.map fun x => ⟨x, [(x, x)]⟩, [], [("x", "x"), ("y", "y"), ("z", "z")]⟩
  let init : Module := ⟨"init", [], [(7, .decl .const "other" (.bool false)),
    (4, .decl .const "seed" (.bool true))], [("seed", "seed"), ("other", "other")]⟩
  let reader (x : String) (id : Nat) : Module :=
    let src := if wrong && x == "y" then "other" else "seed"
    ⟨x, [⟨"init", [(src, "alias")]⟩], [(id, .decl .var x (.var "alias"))], [(x, x)]⟩
  ⟨"entry", [entry, init, reader "x" 3, reader "y" 6, reader "z" 1]⟩

private def observe (run : Nat → Program → Res World.probe Unit) (cost : Nat) : IO Unit := do
  for rev in [false, true] do
    let p := exampleProgram rev false
    let .ok mods _ := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
    let ids := (unitsOf mods).map (·.id)
    unless ids == (if rev then [7, 4, 1, 3, 6] else [7, 4, 3, 6, 1]) do throw (IO.userError "wrong schedule")
    for n in [:cost] do
      let .fuel := run n p | throw (IO.userError "completed early")
    let .ok () t := run cost p | throw (IO.userError "threshold")
    let cells ← IO.ofExcept (EntryExports.resolve p.entry mods)
    for x in ["x", "y", "z"] do
      let some a := cells.lookup x | throw (IO.userError "missing export")
      unless t.cellAt a == some ⟨some (.bool true), true⟩ do throw (IO.userError "missed copy")

private def startup : IO Unit := do
  let p ← IO.ofExcept (LinkedInput.installTemplates (exampleProgram false false) [])
  let q ← IO.ofExcept (LinkedInput.installTemplates (exampleProgram true false) [])
  let d : Display := [(⟨4, "seed"⟩, "sharedSeed")]
  let w := readOnceWorld
  have observed : ({} : HostPremises).Satisfied w := by simp [HostPremises.Satisfied]
  let pair ← IO.ofExcept (LinkedBehavior.checkProbePair p q)
  let ⟨cert⟩ ← IO.ofExcept (SeededSchedule.certifyPair pair [7] 4)
  let src ← IO.ofExcept (MachineStartup.produce [] p d 4 observed)
  let ⟨dst, _⟩ := cert.startup (pair.after.forWorld w d) src
  let exports ← IO.ofExcept (EntryExports.resolve q.entry dst.linked.linked)
  unless dst.evaluated.display == d && dst.final.display == d do throw (IO.userError "display")
  for x in ["x", "y", "z"] do
    let some addr := exports.lookup x | throw (IO.userError "missing startup export")
    unless dst.evaluated.cellAt addr == some ⟨some (.bool true), true⟩ &&
        dst.final.cellAt addr == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "startup missed a copy")
  let .error "machine evaluation exhausted" := MachineStartup.produce [] p d 3 observed
    | throw (IO.userError "transferred exhaustion")

public def main : IO Unit := do
  startup
  let ⟨_⟩ ← IO.ofExcept (SeededSchedule.check (exampleProgram false false) (exampleProgram true false) [7] 4)
  let .error "expected copies of the producer" :=
      SeededSchedule.check (exampleProgram false true) (exampleProgram true true) [7] 4
    | throw (IO.userError "different source accepted")
  -- The real prefix must end at the producer. Neither a live literal of
  -- the wrong address nor a copy misclassified as a literal suffices.
  let .error "nonliteral prefix" :=
      SeededSchedule.check (exampleProgram false false) (exampleProgram false false) [7, 4] 3
    | throw (IO.userError "accepted a copy in the literal prefix")
  let .error "source prefix" :=
      SeededSchedule.check (exampleProgram false false) (exampleProgram true false) [] 4
    | throw (IO.userError "ignored the leading literal")
  let .error "candidate prefix" :=
      SeededSchedule.check (LinkedSeedCopies.program false false) (LinkedSeedCopies.program false true) [] 0
    | throw (IO.userError "cycle reached the copy phase")
  observe (runProgram World.probe []) 2
  observe (Machine.runProgram World.probe []) 4
