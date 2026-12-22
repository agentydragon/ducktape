module

import Checker.InputSlices

open Debundle.Request

open EsmSplit Debundle.Checker

private def entry := "entry.mjs"
private def library := "library.mjs"
private def target := "sub/factory.mjs"
private def left := "function () { /* 🌱 L */ return seed; }"
private def right := "function () { /* 🌱 R */ return 7; }"

private def outer (inner : String) :=
  "function make() {\n return [" ++ inner ++ ", " ++ right ++ "];\n}"

private def split (inner : String) (ops : List Operation := []) : Except String CallableReceiver.Plan :=
  CallableReceiver.prepare
    [(entry, "import { result } from './library.mjs'; export const answer = result;"),
     (library, "/* 🌱 */ const seed = 7; " ++ outer inner ++ " export const result = make();")]
    entry (.move ⟨library, target, [0, 1], .exact []⟩ :: ops)

private def check (p : CallableReceiver.Plan) (wanted : List (Nat × String)) : IO Unit := do
  let some s := InputSlices.derive? p | throw (IO.userError "no input witness")
  -- Two entry units precede the library. Its local ordinal 1 is graph unit 3.
  unless s.entries.length == wanted.length && wanted.all (fun (k, t) => s.entries.contains ((3, k), t)) do
    throw (IO.userError s!"unexpected eligible slices: {repr s.entries}")

public def main : IO Unit := do
  -- Arrows and computed data-property callbacks remain outside this view.
  let source := "const seed = 7; const key = 'choose'; " ++
    "const api = { read: " ++ left ++ ", other: " ++ right ++ " }; " ++
    "const mixed = { skip: () => 0, read: " ++ right ++ " }; " ++
    "const dynamic = { [key]: function named(){ return 1; } }; " ++
    "const method = { read(){ return 2; } }; const getter = { get read(){ return 3; } };"
  let properties := fun ops => CallableReceiver.prepare [(entry, source)] entry ops
  let some original := InputSlices.derive? (← IO.ofExcept (properties [])) |
    throw (IO.userError "missing object projection")
  let members := [((5, 1), "read(){ return 2; }"), ((6, 1), "get read(){ return 3; }")]
  unless original.entries == [((2, 1), left), ((2, 2), right)] ++ members do
    throw (IO.userError s!"wrong object sites: {repr original.entries}")
  let renamed ← IO.ofExcept (properties [.rename ⟨entry, "seed", "initial"⟩])
  let some edited := InputSlices.derive? renamed | throw (IO.userError "missing renamed projection")
  unless edited.entries == [((2, 2), right)] ++ members do throw (IO.userError "wrong object capture after rename")
  check (← IO.ofExcept (split left)) [(1, outer left), (2, left), (3, right)]
  check (← IO.ofExcept (split left [.rename ⟨target, "seed", "start"⟩])) [(3, right)]
  check (← IO.ofExcept (split "function () { return import('./dep.mjs'); }")) [(3, right)]
