module

public import NativeJS.UnicodeTables

@[expose] public section
/-!
# ECMAScript identifier code points

Bazel generates non-ASCII identifier ranges from the Unicode Character Database.
Handle ECMAScript's extra identifier characters here.
-/

namespace NativeJS.Unicode

partial def contains (ranges : Array (Nat × Nat)) (cp low high : Nat) : Bool :=
  if low < high then
    let mid := (low + high) / 2
    let (first, last) := ranges[mid]!
    if cp < first then contains ranges cp low mid
    else if cp > last then contains ranges cp (mid + 1) high
    else true
  else false

def isIdStart (c : Char) : Bool :=
  let cp := c.toNat
  if cp < 128 then c.isAlpha || c == '_' || c == '$'
  else contains startRanges cp 0 startRanges.size

def isIdContinue (c : Char) : Bool :=
  let cp := c.toNat
  if cp < 128 then c.isAlphanum || c == '_' || c == '$'
  else
    cp == 0x200c || cp == 0x200d ||
      contains startRanges cp 0 startRanges.size ||
      contains extraContinueRanges cp 0 extraContinueRanges.size

end NativeJS.Unicode

end
