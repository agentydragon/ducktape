module

public import Operations.AlignedScalarRows
public import EsmSplit.CoreJS.Modules.ConstructedOutput
public import NativeJs.Input

@[expose] public section

namespace EsmSplit.Approaches.Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior

/-- Parse each source string independently; the skeleton supplies paths and original
ordinals only. This is a fixed layout, not a planner or a filesystem publication. -/
def decode (files : List (String × List Nat × String)) : Except String Program := do
  let parsed ← files.mapM fun (path, _, text) => do
    let ast ← NativeJs.resolveSource text
    return (path, ast.program)
  let modules := files.map fun (path, ordinals, _) =>
    ({ name := path, imports := [], exports := [], body := ordinals.map fun i => (i, .expr .undef) } : CoreJS.Module)
  ConstructedOutput.decodeConstructedOutput (.ofList parsed) ⟨"main.mjs", modules⟩

def sourceText := "const a = 2; const b = 3; const c = 9; export const result = a + b + c;"

def sourceProgram : Except String Program :=
  decode [("main.mjs", [0,1,2,3], sourceText)]

def targetProgram (redirect := false) : Except String Program :=
  let names := if redirect then "c as a, c" else "a, c"
  decode [("main.mjs", [3], "import {" ++ names ++ "} from './main/pair.mjs'; import { b } from './main/middle.mjs'; export const result = a + b + c;"),
    ("main/pair.mjs", [0,2], "export const a = 2; export const c = 9;"),
    ("main/middle.mjs", [1], "export const b = 3;")]

end EsmSplit.Approaches.Operations.AlignedScalarFixture

end
