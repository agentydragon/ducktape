module

public import EsmSplit.CoreJS.JSString

@[expose] public section

namespace CoreJS.RegExpSubstitution

inductive Part where
  | literal (unit : UInt16)
  | matched
  | first

/-- No GetSubstitution token can start with a dollar and this unit.
Reserve the context, numeric and named forms even when not implemented. -/
def literalFollower (t : UInt16) : Bool :=
  ![36, 38, 39, 60, 96].contains t && !(48 ≤ t && t ≤ 57)

/-- Compile a replacement before searching. Accept $1 only with a
declared capture. Decline all two-digit forms so $10 is never tokenized
as an ordinary $1 followed by a digit. -/
def parse (hasCapture : Bool) : List UInt16 → Option (List Part)
  | [] => some []
  | c :: rest =>
    if c == 36 then
      match rest with
      | [] => some [.literal 36]
      | t :: tail =>
        if t == 36 then (parse hasCapture tail).map (.literal 36 :: ·)
        else if t == 38 then (parse hasCapture tail).map (.matched :: ·)
        else if t == 49 && hasCapture && !tail.head?.any (fun d => 48 ≤ d && d ≤ 57) then
          (parse hasCapture tail).map (.first :: ·)
        else if literalFollower t then
          (parse hasCapture tail).map (.literal 36 :: .literal t :: ·)
        else none
    else (parse hasCapture rest).map (.literal c :: ·)

/-- GetSubstitution inserts the complete match or the participating slot.
An unmatched capture in a different alternative contributes no units. -/
def expand (parts : List Part) (matched : List UInt16) (slot : Option (List UInt16)) : List UInt16 :=
  parts.flatMap fun
    | .literal c => [c]
    | .matched => matched
    | .first => slot.getD []

/-- Shared ceiling for unit and fixed-literal replacements, in UTF-16 units. -/
def outputLimit : Nat := 131072

/-- With no captures and a one-unit match, each parsed part emits at most
one unit. Debit only actual hits and copied misses. Build pieces on return
so a refusal cannot allocate even a partial result. -/
def scan (units : List UInt16) (parts : List Part) : Nat → List UInt16 → Option (List UInt16)
  | _, [] => some []
  | remaining, c :: tail =>
    if units.contains c then
      if parts.length ≤ remaining then
        (scan units parts (remaining - parts.length) tail).map (expand parts [c] none ++ ·)
      else none
    else if 0 < remaining then
      (scan units parts (remaining - 1) tail).map (c :: ·)
    else none

def replace (units : List UInt16) (text replacement : JSString) : Option JSString := do
  let input := text.units
  let template := replacement.units
  guard (input.length ≤ 4096 ∧ template.length ≤ 4096 ∧ input.length * units.length ≤ 524288)
  let parts ← parse false template
  return JSString.ofUnits (← scan units parts outputLimit input)

end CoreJS.RegExpSubstitution

end
