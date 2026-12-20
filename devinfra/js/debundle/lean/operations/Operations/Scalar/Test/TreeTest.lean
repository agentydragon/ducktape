module

import Operations.Scalar.Joined
import Operations.Scalar.Tree
import EsmSplit.CoreJS.Machine.Machine

namespace EsmSplit.Approaches.Operations.ScalarTree

open CoreJS CoreJS.LinkedBehavior ModuleFiles

private def result (p : Program) (mode : ScalarSchedule.Mode) : Except String Val := do
  let link ← checkLink p
  let ids := (unitsOf link.linked).map (·.id)
  let order := match mode with
    | .full => [0,2,1,3]
    | .mixed => [0,3,1,2,4]
  unless ids == order do throw s!"unexpected staged order {ids}"
  let api ← EntryExports.resolve p.entry link.linked
  let some cell := api.lookup "result" | throw "missing result"
  let .ok () s := Machine.runProgram World.probe [] 128 p | throw "startup did not complete"
  let .ok v _ := readCell cell s | throw "result not initialized"
  return v

/-- Change the provider name only. Both declarations and all executable
source identities, filenames, and dependency order remain unchanged. -/
private def redirect (p : ESTree.Program) : ESTree.Program :=
  { p with body := p.body.map fun top => match top.item with
      | .import_ d => { top with item := .import_ { d with specifiers := d.specifiers.map fun spec =>
          match spec with
          | .named (.identifier src) dest =>
            if src.name == "a" && dest.name == "a" then .named (.identifier { src with name := "c" }) dest else spec
          | _ => spec } }
      | _ => top }

private def exercise {input log shape} (p : Plan input log shape) (mode : ScalarSchedule.Mode)
    (root : System.FilePath) : IO Unit := do
  let run := fun out work fuel => stage p out work fun tree physical => do
    let verified ← ScalarJoined.verify p.initialized p.applied fuel tree physical mode
    unless (← result verified.program mode) == .num 14 do throw "wrong staged result"
  let good := root / "good"
  IO.ofExcept (← run good (root / "good-work") 128)
  unless ← (good / entry).pathExists do throw (IO.userError "missing promoted entry")
  let short := root / "short"
  let .error "machine evaluation exhausted" ← run short (root / "short-work") 1 |
    throw (IO.userError "expected startup refusal before promotion")
  if ← short.pathExists then throw (IO.userError "exhausted startup was promoted")
  -- Redirect the emitter input before writing. The files agree with that input,
  -- but GraphRealization must compare them with the unchanged p.final.
  let bad := root / "bad"
  let parts := (← IO.ofExcept p.parts).map fun part =>
    match part.programs.get? entry with
    | some m => { part with programs := part.programs.insert entry (redirect m) }
    | none => part
  let refused ← certifyOutput (α := Unit) parts bad (root / "bad-work") fun tree => pure do
    let decoded ← GraphRealization.decode input p.final tree
    unless decide ((owners decoded).Perm shape) do throw "bad control changed owners or requests"
    let q ← LinkedInput.installTemplates decoded p.final.templates
    unless (← result q mode) == .num 21 do throw "bad control did not redirect the result"
    let ⟨_⟩ ← GraphRealization.check input p.initial p.final tree
    pure ()
  let .error "reread output differs from the constructed CoreJS program" := refused |
    throw (IO.userError "expected physical program identity refusal")
  if ← bad.pathExists then throw (IO.userError "rejected output was promoted")

/-- With no edits, even trivia outside the declaration survives staging. -/
private def unchanged (root : System.FilePath) : IO Unit := do
  let source := "/* keep */ export const result   = 14; // end\n"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let plan ← IO.ofExcept (prepareFor input [] [(entry, [0], [])])
  let out := root / "unchanged"
  IO.ofExcept (← stage plan out (root / "unchanged-work") fun _ _ => pure ())
  unless (← IO.FS.readBinFile (out / entry)) == source.toUTF8 do
    throw (IO.userError "unchanged entry was reprinted")

private def suite (root : System.FilePath) : IO Unit := do
  unchanged root
  let fixture ← IO.ofExcept prepare
  exercise fixture.plan .full root
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "const a = 2; const b = 3; var idle; const c = 9; export const result = a + b + c;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let log := [Operation.batch [⟨entry, pair, [0,3], .declared []⟩, ⟨entry, middle, [1], .declared []⟩]
    requests .checked]
  let shape : Shape := [(entry, [2,4], [pair, middle]), (pair, [0,3], []), (middle, [1], [])]
  let mixed ← IO.ofExcept (prepareFor input log shape)
  IO.FS.withTempDir (exercise mixed .mixed)

end EsmSplit.Approaches.Operations.ScalarTree

public def main : IO Unit :=
  IO.FS.withTempDir EsmSplit.Approaches.Operations.ScalarTree.suite
