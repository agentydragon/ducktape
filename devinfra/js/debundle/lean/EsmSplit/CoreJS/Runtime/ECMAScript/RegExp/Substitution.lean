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

def replace (units : List UInt16) (text replacement : JSString) : Option JSString := do
  let parts ← parse false replacement.units
  return JSString.ofUnits (text.units.flatMap fun c => if units.contains c then expand parts [c] none else [c])

end CoreJS.RegExpSubstitution

end
