module

public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Capture

@[expose] public section

namespace CoreJS.RegExpLiteral

/-- [RegExpBuiltinExec](https://tc39.es/ecma262/#sec-regexpbuiltinexec) for
a nonempty sequence of fixed, case-sensitive atoms. Require the shared ASCII
literal reader to consume the entire pattern, including any syntax escapes.
On a miss, advance one UTF-16 unit; on a hit, skip the full match in the
original input. Fuel exhaustion declines rather than returning partial text. -/
def scan (global : Bool) (needle piece : List UInt16) :
    Nat → List UInt16 → Option (List UInt16)
  | _, [] => some []
  | 0, _ :: _ => none
  | fuel + 1, c :: tail =>
    if needle.isPrefixOf (c :: tail) then
      let rest := (c :: tail).drop needle.length
      if global then (scan global needle piece fuel rest).map (piece ++ ·)
      else some (piece ++ rest)
    else (scan global needle piece fuel tail).map (c :: ·)

/-- [RegExp.prototype @@replace](https://tc39.es/ecma262/#sec-regexp.prototype-@@replace).
With no captures, callbacks or context substitutions, every match expands
to the same piece. Check the template even for a miss. The caller guards
ordinary dispatch and handles the global lastIndex reset. -/
def replace (pattern flags : String) (text replacement : JSString) : Option JSString := do
  guard (flags = "" ∨ flags = "g")
  guard (pattern.length ≤ 256 ∧ text.units.length ≤ 1024 ∧ replacement.units.length ≤ 256)
  let (needle, []) ← RegExpCapture.literal pattern.toList | none
  guard (needle ≠ [])
  let parts ← RegExpSubstitution.parse false replacement.units
  let piece := RegExpSubstitution.expand parts needle none
  return JSString.ofUnits (← scan (flags == "g") needle piece text.units.length text.units)

end CoreJS.RegExpLiteral
