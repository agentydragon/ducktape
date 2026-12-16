module

public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Substitution
import NativeJs.RegExp

public section

namespace CoreJS.RegExpCapture

abbrev Units := List UInt16

structure LazyTail where
  requireOne : Bool
  delimiter : Units

structure Branch where
  fixed : Units
  slot : Option Units
  suffix : Option LazyTail := none

/-- Read literal ASCII up to the first metacharacter. Quoting a syntax
character consumes it, so escaped bars and parentheses never split groups. -/
def literal : List Char → Option (Units × List Char)
  | [] => some ([], [])
  | '\\' :: c :: rest => do
    guard (NativeJs.RegExp.syntaxCharacter.contains c)
    let (units, tail) ← literal rest
    return (c.toNat.toUInt16 :: units, tail)
  | c :: rest => do
    if NativeJs.RegExp.syntaxCharacter.contains c then return ([], c :: rest)
    guard (32 ≤ c.toNat && c.toNat < 127)
    let (units, tail) ← literal rest
    return (c.toNat.toUInt16 :: units, tail)

/-- The only variable-width tail is a lazy dot repetition followed by
a terminal positive assertion on a nonempty literal. A continuation after
the assertion would require backtracking and is rejected by branches. -/
private def finish (fixed : Units) (slot : Option Units) (rest : List Char) :
    Option (Branch × List Char) := do
  if let '.' :: q :: '?' :: '(' :: '?' :: '=' :: inside := rest then
    guard (q == '*' || q == '+')
    let (delimiter, ')' :: tail) ← literal inside | none
    guard (!delimiter.isEmpty)
    return (⟨fixed, slot, some ⟨q == '+', delimiter⟩⟩, tail)
  return (⟨fixed, slot, none⟩, rest)

/-- Every branch starts with a nonempty fixed part, which can include
one nonempty literal capture. -/
private def branch (cs : List Char) : Option (Branch × List Char) := do
  let (before, rest) ← literal cs
  if let '(' :: inside := rest then
    let (group, ')' :: after) ← literal inside | none
    guard (!group.isEmpty)
    let (suffix, tail) ← literal after
    return ← finish (before ++ group ++ suffix) (some group) tail
  guard (!before.isEmpty)
  finish before none rest

private def branches (cs : List Char) : Nat → Option (List Branch)
  | 0 => none
  | n + 1 => do
    let (b, rest) ← branch cs
    match rest with
    | [] => return [b]
    | '|' :: more => return b :: (← branches more n)
    | _ => none

/-- Count slots across the entire disjunction, including branches that
might never match. Reject an unsupported suffix before scanning any input. -/
def compile (pattern : String) : Option (List Branch) := do
  guard (pattern.length ≤ 256)
  let choices ← branches pattern.toList 16
  guard (choices.countP (·.slot.isSome) == 1)
  return choices

structure Hit where
  matched : Units
  slot : Option Units
  rest : Units

/-- Without the Unicode and dotAll flags, dot advances by one UTF-16
unit and cannot consume a LineTerminator. -/
@[expose] def dot (c : UInt16) : Bool :=
  c != 10 && c != 13 && c != 0x2028 && c != 0x2029

/-- Try the assertion before consuming the next dot, except for the
mandatory first unit of .+?. Leave the delimiter in the remaining input. -/
@[expose] def seek (delimiter : Units) (requireOne : Bool) : Units → Option (Units × Units)
  | [] => none
  | c :: tail =>
    if !requireOne && delimiter.isPrefixOf (c :: tail) then some ([], c :: tail)
    else if dot c then (seek delimiter false tail).map fun (cs, rest) => (c :: cs, rest)
    else none

@[expose] def attempt (b : Branch) (input : Units) : Option Hit :=
  if !b.fixed.isEmpty && b.fixed.isPrefixOf input then
    let tail := input.drop b.fixed.length
    match b.suffix with
    | none => some ⟨b.fixed, b.slot, tail⟩
    | some s => (seek s.delimiter s.requireOne tail).map fun (cs, rest) =>
      ⟨b.fixed ++ cs, b.slot, rest⟩
  else none

/-- Each alternative gets a fresh slot. Commit to the first success at
this position before considering any later starting position. -/
@[expose] def first (choices : List Branch) (input : Units) : Option Hit :=
  choices.findSome? (fun b => attempt b input)

/-- At a candidate position the matcher knows whether it is at the start
of the original subject and which UTF-16 code unit comes next. -/
abbrev Choices := Bool → UInt16 → List Branch

@[expose] def scan (choices : Choices) (parts : List RegExpSubstitution.Part) :
    Nat → Bool → Units → Option Units
  | _, _, [] => some []
  | 0, _, _ :: _ => none
  | n + 1, initial, c :: tail => do
    match first (choices initial c) (c :: tail) with
    | none => return c :: (← scan choices parts n false tail)
    | some hit =>
      -- The compiled slot is a slice of the match. Enforce its size even
      -- for arbitrary Choices before expanding any repeated $1 tokens.
      guard ((hit.slot.getD []).length ≤ hit.matched.length)
      let piece := RegExpSubstitution.expand parts hit.matched hit.slot
      return piece ++ (← scan choices parts n false hit.rest)

/-- Precharge all possible starting positions and all alternatives.
A fixed part compares at most its width in units. A lazy tail tries at
most n positions, each with one delimiter comparison and one dot test.
An over-budget request must decline before choosing any alternative. -/
@[expose] def searchBound (choices : List Branch) (n : Nat) : Nat :=
  n * (choices.map fun b => b.fixed.length + match b.suffix with
    | none => 0
    | some s => n * (s.delimiter.length + 1)).sum

/-- Each template unit emits at most the width of the nonempty match.
Misses copy one unit even with an empty template. Trade input length against
template length within the original worst-case expansion budget. -/
@[expose] def withinBudget (n width bound : Nat) : Bool :=
  n ≤ 4096 && width ≤ 256 && n * max 1 width ≤ 1024 * 256 && bound ≤ 1048576

@[expose] def replaceWith (choices : Choices) (bound : Nat) (text replacement : JSString) : Option JSString := do
  let input := text.units
  guard (withinBudget input.length replacement.units.length bound)
  let parts ← RegExpSubstitution.parse true replacement.units
  return JSString.ofUnits (← scan choices parts input.length true input)

@[expose] def replace (choices : List Branch) (text replacement : JSString) : Option JSString :=
  replaceWith (fun _ _ => choices) (searchBound choices text.units.length) text replacement

end CoreJS.RegExpCapture

end
