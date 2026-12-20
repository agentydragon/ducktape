module

import EsmSplit.CoreJS.ConstWriterLowering
import EsmSplit.CoreJS.Equivalence.SyntaxMatch
import EsmSplit.CoreJS.Modules.ConstructedOutput
import NativeJs.Input

open CoreJS CoreJS.ConstWriterLowering

private def writer (target : Target) (rhs : Expr := .num 3) : Stmt :=
  .funDecl (.mk (.fixed "write") .normal false [] [.expr (.assign target rhs)] (some (12, 30)))

private def owner (target : Target) : CoreJS.Module :=
  ⟨"owner", [], [(2, .decl .const "initial" (.num 1)), (7, writer target)],
    [("initial", "initial"), ("write", "write")]⟩

private def relay (body : List (Nat × Stmt)) : CoreJS.Module :=
  ⟨"entry", [⟨"owner", [("initial", "a"), ("write", "b")]⟩], body, [("v", "a"), ("f", "b")]⟩

private def expect (p expected : Program) (what : String) : IO Unit := do
  unless (SyntaxMatch.programEq (lower p) expected).isSome do
    throw (IO.userError what)

/-- The skeleton supplies only ordinals. Neither the target kind nor
the literal can come from an expected statement. -/
private def decoded : IO Unit := do
  let original ← IO.ofExcept (NativeJs.resolveSource
    "const initial = 1; function write() { initial = 3; } export { initial, write };")
  let entry := "entry.mjs"
  let stub : Stmt := .expr .undef
  let raw ← IO.ofExcept (ConstructedOutput.decodePhysical
    (.ofList [(entry, original.program)]) ⟨entry, [⟨entry, [], [(0, stub), (1, stub)], []⟩]⟩)
  let provider ← IO.ofExcept (NativeJs.resolveSource "export const initial = 1;")
  let moved ← IO.ofExcept (NativeJs.resolveSource
    "import { initial } from './entry.mjs'; export function write() { initial = 3; }")
  let file := "writer.mjs"
  let actual ← IO.ofExcept (ConstructedOutput.decodePhysical
    (.ofList [(entry, provider.program), (file, moved.program)])
    ⟨file, [⟨entry, [], [(0, stub)], []⟩, ⟨file, [], [(1, stub)], []⟩]⟩)
  let [before] := raw.modules | throw (IO.userError "missing original")
  let [after] := (lower raw).modules | throw (IO.userError "missing local writer")
  let [_, imported] := actual.modules | throw (IO.userError "missing imported writer")
  let [_, first] := before.body | throw (IO.userError "original shape")
  let [_, second] := after.body | throw (IO.userError "local shape")
  let [third] := imported.body | throw (IO.userError "import shape")
  unless (SyntaxMatch.unitEq first third).isNone && (SyntaxMatch.unitEq second third).isSome do
    throw (IO.userError "canonical local and imported writer differ")
  expect actual actual "changed the independently decoded import"

public def main : IO Unit := do
  decoded
  let raw := owner (.var "initial")
  let canonical := owner (.frozen "initial")
  expect ⟨"owner", [raw]⟩ ⟨"owner", [canonical]⟩ "local writer"
  expect ⟨"entry", [relay [], raw]⟩ ⟨"entry", [relay [], canonical]⟩ "co-moved writer"
  -- Same executed statements and heap, but the entry now exposes the
  -- initialized value under the public name of the writer.
  let some localPair := check? ⟨"entry", [relay [], raw]⟩
    | throw (IO.userError "missing co-move link")
  let wrong := {relay [] with exports := [("v", "a"), ("f", "a")]}
  if (bridge? localPair.source ⟨"entry", [wrong, canonical]⟩).isSome then
    throw (IO.userError "accepted a relay redirecting the writer export")
  if (bridge? localPair.source ⟨"entry", [relay [], raw]⟩).isSome then
    throw (IO.userError "accepted the unchanged local code as frozen")
  let imported : CoreJS.Module :=
    ⟨"writer", [⟨"owner", [("initial", "initial")]⟩], [(7, writer (.frozen "initial"))], [("write", "write")]⟩
  let provider : CoreJS.Module := ⟨"owner", [], [(2, .decl .const "initial" (.num 1))], [("initial", "initial")]⟩
  let split : Program := ⟨"writer", [imported, provider]⟩
  expect split split "already frozen import"
  let extra : Program := ⟨"entry", [relay [(9, .expr (.call (.var "b") []))], raw]⟩
  expect extra extra "third executable unit in importer"
  let unreachable : Program := ⟨"owner", [raw, {relay [] with body := [(9, .expr .undef)]}]⟩
  expect unreachable unreachable "extra body outside the linked order"
  let init := Stmt.decl .const "initial" (.num 1)
  let write := writer (.var "initial")
  for (reason, statements) in [
    ("early call", [.expr (.call (.var "write") []), init, write]),
    ("mutable cell", [.decl .let_ "initial" (.num 1), write]),
    ("callback RHS", [init, writer (.var "initial") (.call (.var "write") [])]),
    ("wrong target", [init, writer (.var "missing")]),
    ("writer first", [write, init])] do
    let p := Program.single statements
    expect p p reason
