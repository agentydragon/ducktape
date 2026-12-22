module

public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Capture

@[expose] public section

namespace CoreJS.RegExpLiteral

/-- Count UTF-16 units before allocating even one expansion. A matched
part inserts the entire needle; this matcher has no capture slot. -/
def pieceLength (width : Nat) : List RegExpSubstitution.Part → Nat
  | [] => 0
  | .literal _ :: rest => 1 + pieceLength width rest
  | .matched :: rest => width + pieceLength width rest
  | .first :: rest => pieceLength width rest

/-- Maximum number of UTF-16 units in one piece or the entire result. -/
abbrev outputLimit : Nat := RegExpSubstitution.outputLimit

/-- [RegExpBuiltinExec](https://tc39.es/ecma262/#sec-regexpbuiltinexec) for
a nonempty sequence of fixed, case-sensitive atoms. Require the shared ASCII
literal reader to consume the entire pattern, including any syntax escapes.
On a miss, advance one UTF-16 unit; on a hit, skip the full match in the
original input. Charge each hit and copied unit
before recursion, so an oversized result fails before any concatenation. -/
def scan (global : Bool) (needle piece : List UInt16) :
    Nat → Nat → List UInt16 → Option (List UInt16)
  | _, _, [] => some []
  | 0, _, _ :: _ => none
  | fuel + 1, remaining, c :: tail =>
    if needle.isPrefixOf (c :: tail) then
      let rest := (c :: tail).drop needle.length
      if global then
        if piece.length ≤ remaining then
          (scan global needle piece fuel (remaining - piece.length) rest).map (piece ++ ·)
        else none
      else if piece.length + rest.length ≤ remaining then some (piece ++ rest)
      else none
    else if 0 < remaining then
      (scan global needle piece fuel (remaining - 1) tail).map (c :: ·)
    else none

/-- [RegExp.prototype @@replace](https://tc39.es/ecma262/#sec-regexp.prototype-@@replace).
With no captures, callbacks or context substitutions, every match expands
to the same piece. Check the template even for a miss. The caller guards
ordinary dispatch and handles the global lastIndex reset. Bound parse and
scan depth separately from worst-case prefix comparisons (one attempt per
input unit) and the actual output size, so sparse matches remain cheap. -/
def replace (pattern flags : String) (text replacement : JSString) : Option JSString := do
  guard (flags = "" ∨ flags = "g")
  guard (pattern.length ≤ 256 ∧ text.units.length ≤ 4096 ∧ replacement.units.length ≤ 4096)
  let (needle, []) ← RegExpCapture.literal pattern.toList | none
  guard (needle ≠ [] ∧ text.units.length * needle.length ≤ 524288)
  let parts ← RegExpSubstitution.parse false replacement.units
  guard (pieceLength needle.length parts ≤ outputLimit)
  let piece := RegExpSubstitution.expand parts needle none
  return JSString.ofUnits (← scan (flags == "g") needle piece text.units.length outputLimit text.units)

end CoreJS.RegExpLiteral
