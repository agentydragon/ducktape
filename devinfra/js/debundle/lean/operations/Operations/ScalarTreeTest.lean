module

import Operations.ScalarTree
import EsmSplit.CoreJS.Machine

namespace EsmSplit.Approaches.Operations.ScalarTree

open CoreJS CoreJS.LinkedBehavior ModuleFiles

private def result (p : Program) : Except String Val := do
  let link ← checkLink p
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

private def suite (root : System.FilePath) : IO Unit := do
  let fixture ← IO.ofExcept prepare
  let p := fixture.plan
  let good := root / "good"
  IO.ofExcept (← stage p good (root / "good-work") fun _ physical => do
    let actual := realized p physical
    let ⟨q, _, _⟩ ← actual.output
    unless (← result q) == .num 14 do throw "wrong staged result"
    pure ())
  unless ← (good / entry).pathExists do throw (IO.userError "missing promoted entry")
  -- Redirect the emitter input before writing. The files agree with that input,
  -- but GraphRealization must compare them with the unchanged p.final.
  let bad := root / "bad"
  let parts := (← IO.ofExcept p.parts).map fun part =>
    match part.programs.get? entry with
    | some m => { part with programs := part.programs.insert entry (redirect m) }
    | none => part
  let refused ← certifyOutput (α := Unit) parts bad (root / "bad-work") fun tree => pure do
    let decoded ← GraphRealization.decode fixture.input p.final tree
    unless decide ((owners decoded).Perm wanted) do throw "bad control changed owners or requests"
    let q ← LinkedInput.installTemplates decoded p.final.templates
    unless (← result q) == .num 21 do throw "bad control did not redirect the result"
    let ⟨_⟩ ← GraphRealization.check fixture.input p.initial p.final tree
    pure ()
  let .error "reread output differs from the constructed CoreJS program" := refused |
    throw (IO.userError "expected physical program identity refusal")
  if ← bad.pathExists then throw (IO.userError "rejected output was promoted")

end EsmSplit.Approaches.Operations.ScalarTree

public def main : IO Unit :=
  IO.FS.withTempDir EsmSplit.Approaches.Operations.ScalarTree.suite
