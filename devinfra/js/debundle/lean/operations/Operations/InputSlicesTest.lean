module

import Operations.InputSlices

open EsmSplit EsmSplit.Approaches.Operations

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
  check (← IO.ofExcept (split left)) [(1, outer left), (2, left), (3, right)]
  check (← IO.ofExcept (split left [.rename ⟨target, "seed", "start"⟩])) [(3, right)]
  check (← IO.ofExcept (split "function () { return import('./dep.mjs'); }")) [(3, right)]
