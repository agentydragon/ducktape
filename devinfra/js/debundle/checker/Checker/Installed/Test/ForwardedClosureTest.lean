module

import Checker.Machine.Compose
import Checker.Graph
import Checker.Startup.Transfer
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

public def main : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "function pass(fn){return fn;} export const marker=42; export const reader=pass(()=>marker);")
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [] entry.name input)
  let op : MoveOperation :=
    { source := entry.name, target := "moved.mjs", units := [0,2], importOrder := .exact [entry.name] }
  let moved ← IO.ofExcept ((graph.apply (.move op) []).mapError (·.reason))
  let pair : CheckedProbePair moved.installed moved.layout.installed :=
    ⟨(← IO.ofExcept moved.originalLink).link, ← IO.ofExcept moved.layout.link⟩
  let layout : CheckedSchedule moved.promises _ _ := ⟨pair, moved.layout.proof⟩
  let some ⟨family⟩ := layout.checkedFor? | throw (IO.userError "missing installed machine family")
  unless layout.proof.strength == .allOutcomes do throw (IO.userError "weakened closure exchange")
  have _exports := family.sameExports
  have _run := fun w hw d fuel => MachineCheckpoint.transfer (family.before w hw d fuel)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let ⟨empty, _, exports⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exports empty))
  unless (Compose.check? work boundary).isSome do throw (IO.userError "wrong reached cut")
  for units in [work.left,work.right] do
    let .fuel := Machine.runUnits 16 units pair.before.ready | throw (IO.userError "early completion")
    let .ok () _ := Machine.runUnits 17 units pair.before.ready | throw (IO.userError "late completion")
  let .ok () _ := Machine.runProgram World.probe [] 17 moved.layout.installed
    | throw (IO.userError "installed program or drain did not complete")
