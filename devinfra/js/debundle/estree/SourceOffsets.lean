module

public import ESTree.Syntax

@[expose] public section

/-- Acorn uses UTF-16 code units. Only the offset between the two halves of a
supplementary character is invalid within the source. -/
structure ESTree.SourceOffsets where
  utf16Length : Nat
  surrogateInteriors : Array Nat

namespace ESTree.SourceOffsets

def ranges (text : String) : ESTree.SourceOffsets :=
  Id.run do
    if text.utf8ByteSize == text.length then
      return ⟨text.length, #[]⟩
    let mut offset := 0
    let mut interiors := #[]
    for c in text do
      offset := offset + 1
      if c.toNat > 0xffff then
        interiors := interiors.push offset
        offset := offset + 1
    return ⟨offset, interiors⟩

def validateOffset (source : ESTree.SourceOffsets) (i : Nat) : Except String Unit := do
  if i > source.utf16Length then
    throw s!"source offset {i} past end of module"
  if source.surrogateInteriors.binSearchContains i (· < ·) then
    throw s!"source offset {i} splits a surrogate pair"

def validate (source : ESTree.SourceOffsets) (span : Option ESTree.Span) : Except String Unit := do
  let some ⟨start, stop⟩ := span | throw "source unit has no range"
  source.validateOffset start
  source.validateOffset stop
  if start > stop then
    throw "source range ends before its start"

end ESTree.SourceOffsets

end
