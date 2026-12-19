module

import Operations.CommonNext
import Operations.CommonEntry
import Operations.ScalarTree
import Operations.MixedBatchFixture
import Operations.StartupTransfer

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations MixedBatchFixture

private def source (hidden stop : Bool) : Except String GraphInput := do
  let input ← add {} "entry.mjs" "import {result} from './library.mjs'; export {result};"
  let visibility := if hidden then "" else "export "
  let input ← add input library ("const a = 2; const b = 3; " ++ visibility ++
    "const hidden = 1; export function read() { return hidden; } export const result = a + b;" ++
    (if stop then "throw 7;" else ""))
  return input

private def active (l : CheckedLink p World.probe []) :=
  ((unitsOf l.linked).filter fun u => !u.stmt.inert).map (·.1)

private def exercise (hidden stop : Bool) : IO Unit := do
  let input ← IO.ofExcept (source hidden stop)
  let s ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let req := [("entry.mjs", [library]), (library, [right, left])]
  match seen : s.inspectBatch [] moves req .checked false with
  | .error why =>
    unless hidden && why.reason.contains "hidden" && why.reason.contains "extra 1" do
      throw (IO.userError why.reason)
  | .ok a =>
    if hidden then throw (IO.userError "extra original-module export reached graph construction")
    match hit : CommonValidator.check a.pair with
    | .error why => throw (IO.userError why)
    | .ok r =>
      let step := CommonNext.ofInspection seen r hit
      let next := step.next
      let target ← IO.ofExcept next.layout.link
      let src := active a.pair.before
      let dst := active target
      unless src != dst && next.layout.moves.length == s.layout.moves.length + moves.length do
        throw (IO.userError "expected the active reorder and all requested moves")
      unless next.layout.proof matches .behavioral .allOutcomes _ (.machine _) do
        throw (IO.userError "expected saved machine proof for new layout")
      let .isTrue ps := decEq next.promises [] | throw (IO.userError "promise domain changed")
      have admitted : HostPromise.Worlds next.promises World.probe := by simp [ps, HostPromise.Worlds]
      let d := next.startupDisplay
      let run := next.checkSavedStartup admitted step.exactLevel
      if stop then
        let .throw (.num 7) _ := beforeJobs World.probe d referenceFuel next.layout.installed |
          throw (IO.userError "lost target throw")
        let .error "machine startup did not complete normally" := run |
          throw (IO.userError "invented normal startup for matching throw")
      else
        let _ ← IO.ofExcept run
        let .ok () st := beforeJobs World.probe d referenceFuel next.layout.installed |
          throw (IO.userError "target did not complete")
        let cells ← IO.ofExcept (EntryExports.resolve library target.linked)
        let some addr := cells.lookup "result" | throw (IO.userError "missing published result")
        unless ((st.cellAt addr).bind (·.value)) == some (.num 5) do throw (IO.userError "wrong result")
        let receipt : InstalledExact next.promises next.before.modules next.installed next.layout.installed := by
          rw [step.target, step.baseline, step.original]
          exact a.installedExact (fun w _ => r.checkpoint w)
        let srcLink ← IO.ofExcept (checkLink next.installed)
        let ⟨completed⟩ ← IO.ofExcept (checkLinkedStartup admitted (srcLink.forWorld World.probe d))
        let parts ← IO.ofExcept (ScalarTree.outputParts input next)
        IO.FS.withTempDir fun root => do
          let checked ← EsmSplit.ModuleFiles.certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => pure do
            let ⟨physical⟩ ← GraphRealization.check input s next tree
            let actual := GraphRealization.decode input next tree
            let ⟨installed⟩ ← next.checkInstallation actual
            have _strict : next.Readback false actual := receipt.readback physical.decoded installed completed
            return ()
          IO.ofExcept checked
      IO.println s!"stop={stop}: {src} -> {dst}; {next.layout.moves.length} moves"

public def main : IO Unit := do
  exercise false false
  exercise true false
  exercise false true
