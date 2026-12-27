module

import Checker.Graph.Layout
import Checker.Graph.Transition
import Checker.Graph.Rename
import Checker.Graph.Emit
import CoreJS.Modules.ConstructedOutput
import ESTree.Map
import ESTree.OutputCheck
import ESTree.Print
import NativeJS.Input

open Debundle.Request

open Debundle.Checker

-- Both bindings start at 1. Changing only the local side of an export
-- specifier preserves its public name and initial value but selects another cell.
private def check : Except String Unit := do
  let source := "let left = 1; let right = 1; export { left as selected, right as backup };"
  let parsed ← NativeJS.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let initial ← LinkedGraph.init [] file.name input
  let moved ← (LinkedGraph.applyLayout initial
    { moves := [⟨file.name, "cells.mjs", [0, 1], []⟩], imports := [(file.name, ["cells.mjs"])] } []).mapError (·.reason)
  let requests : List RenameOperation :=
    [⟨"cells.mjs", "left", "temp"⟩, ⟨"cells.mjs", "temp", "current"⟩, ⟨"cells.mjs", "right", "other"⟩]
  let state ← requests.foldlM (fun s op => (s.rename (RenameFacts.ofNodes ·.nodes) op).mapError (·.reason)) moved
  let graph := state.checked
  let [part] := graph.parts | throw "expected one original module"
  let planned ← Debundle.Checker.GraphEmit.corePrograms graph.program graph.nodes source (some file.name) part.renames.display
  let (_, printed) ← Debundle.Checker.GraphEmit.coreProgramsPlaced graph.program graph.nodes source
    (some file.name) part.renames.display
  let firstSourceUnit := printed.toList.flatMap Prod.snd |>.find? (·.bodyIndex > 0)
  let some firstSourceUnit := firstSourceUnit | throw "missing printed source unit after a printer header"
  unless firstSourceUnit.bodyIndex > 0 do throw "printer header shift was not included in the body index"
  let site := firstSourceUnit.collectionSite "left"
  unless site.position == firstSourceUnit.bodyIndex && site.unit == firstSourceUnit.unit && site.binding == "left" do
    throw "collection site lost its printed position or source identity"
  let original ← ESTree.OutputCheck.original source part.renames
  let mut files : ESTree.Files := ∅
  for (name, ast) in planned.toList do
    let text ← ESTree.Print.program original ast
    let read ← NativeJS.resolveSource text
    let verified ← ESTree.OutputCheck.compare original ast read.program
    files := files.insert name (restoreProgram part.renames.restore (· == "cells.mjs") name verified)
  discard <| CoreJS.ConstructedOutput.checkConstructedOutput files graph.program .openWorldReferences

  let some entry := planned.get? file.name | throw "missing entry"
  let text ← ESTree.Print.program original entry
  let changed := text.replace "current as selected" "other as selected"
  if changed == text then throw s!"missing renamed export in {text}"
  let edited ← NativeJS.resolveSource changed
  let .error reason := ESTree.OutputCheck.compare original entry edited.program |
    throw "accepted a retargeted export in the printed entry"
  unless reason.contains "module syntax differs" do throw reason
  -- Exercise the independent identity check even though the syntax check already refused.
  let restored := restoreProgram part.renames.restore (· == "cells.mjs") file.name edited.program
  let .error "reread output differs from the constructed CoreJS program" :=
      CoreJS.ConstructedOutput.checkConstructedOutput (files.insert file.name restored) graph.program .openWorldReferences |
    throw "expected a CoreJS identity mismatch for the retargeted export"

/-- Check CoreJS identity independently of the ESTree partition check. Reparse
after another unit's binders disappear. Redirecting just one use to an
outer parameter of the same spelling must change the constructed program. -/
private def nested : Except String Unit := do
  let source := "const make = x => (x => () => x);"
  let original ← NativeJS.resolveSource ("const earlier = y => y; " ++ source)
  let reread ← NativeJS.resolveSource source (identifierSpans := true)
  let #[_, unit] := original.program.body | throw "expected two declaration units"
  let name := "entry.mjs"
  let m ← CoreJS.LinkedInput.parseLinkedModuleWithOrdinals name #[unit] [1]
  let program : CoreJS.Program := ⟨name, [m]⟩
  let verify (ast : ESTree.Program) :=
    CoreJS.ConstructedOutput.checkConstructedOutput ((∅ : ESTree.Files).insert name ast) program
  discard <| verify reread.program
  let #[top] := reread.program.body | throw "expected one declaration unit"
  let .statement (.declaration (.variable { declarations := #[{ init := some (.arrow outer), .. }], .. })) :=
    top.item | throw "expected arrow"
  let #[.identifier { binder := some binder, .. }] := outer.params | throw "expected parameter"
  let .expression (.arrow { body := .expression (.arrow {
      body := .expression (.identifier { span := some span, .. }), .. }), .. }) := outer.body |
    throw "expected closure"
  let item := Id.run <| ESTree.Map.moduleItem {
    identifier := fun id => if id.span == some span then { id with binder := some binder } else id
    function := pure
    taggedQuasi := pure } top.item
  let .error "reread output differs from the constructed CoreJS program" :=
      verify { reread.program with body := #[{ top with item }] } |
    throw "accepted same-spelling capture in CoreJS"

/-- Distinguish a bare declaration from a write, including the implicit
writes in iteration heads. Class self references use the method's scopes. -/
private def captureSites : Except String Unit := do
  let op : RenameOperation := ⟨"entry.mjs", "x", "y"⟩
  let checkSite (source : String) (expected : Option RenameRefusal.Category) := do
    let parsed ← NativeJS.resolveSource source
    let facts := RenameFacts.ofNodes parsed.program.body
    match op.check facts [] (fun _ => true) (fun _ => false), expected with
    | .ok "x", none => pure ()
    | .error err, some expected => unless err.category == expected do throw err.reason
    | _, _ => throw s!"wrong rename verdict: {source}"
  checkSite "try {} catch (y) { var x; }" none
  checkSite "try {} catch (y) { var x = 1; }" (some .collision)
  checkSite "try {} catch (x) { var x; }" none
  checkSite "try {} catch (x) { var [x] = [1]; }" (some .catchWrite)
  checkSite "try {} catch (x) { for (var x in {}) {} }" (some .catchWrite)
  checkSite "try {} catch (x) { for (var x of []) {} }" (some .catchWrite)
  checkSite "class x { a(y) { return y; } b() { return x; } }" none
  checkSite "class x { a(y) { return x; } }" (some .collision)
  checkSite "let x; function f(a = x) { var y; }" none
  checkSite "let x; function f(a = x, y) {}" (some .collision)
  checkSite "let x; function f(y) { x++; }" (some .collision)

public def main : IO Unit := do
  IO.ofExcept check
  IO.ofExcept nested
  IO.ofExcept captureSites
