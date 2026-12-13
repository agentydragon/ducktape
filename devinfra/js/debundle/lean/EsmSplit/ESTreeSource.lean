module

public import EsmSplit.ESTree.Syntax

@[expose] public section

/-- Acorn uses UTF-16 code units. Only the offset between the two halves of a
supplementary character is invalid within the source. -/
structure ESTreeSource where
  utf16Length : Nat
  surrogateInteriors : Array Nat

namespace ESTreeSource

def ranges (text : String) : ESTreeSource :=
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

def validateOffset (source : ESTreeSource) (i : Nat) : Except String Unit := do
  if i > source.utf16Length then
    throw s!"source offset {i} past end of module"
  if source.surrogateInteriors.binSearchContains i (· < ·) then
    throw s!"source offset {i} splits a surrogate pair"

def validate (source : ESTreeSource) (span : Option ESTree.Span) : Except String Unit := do
  let some ⟨start, stop⟩ := span | throw "source unit has no range"
  source.validateOffset start
  source.validateOffset stop
  if start > stop then
    throw "source range ends before its start"

end ESTreeSource

end

public section
namespace ESTreeSource

/-- A source text indexed by UTF-16 offsets. -/
structure Text where
  private text : String
  /-- Byte positions indexed by UTF-16 offset. ASCII uses the identity map. -/
  private bytePositions : Option (Array (Option Nat))

def Text.ofText (text : String) : Text := Id.run do
  if text.utf8ByteSize == text.length then return ⟨text, none⟩
  let mut positions := #[some 0]
  let mut bytes := 0
  for c in text do
    if c.toNat > 0xffff then positions := positions.push none
    bytes := bytes + c.utf8Size
    positions := positions.push (some bytes)
  return ⟨text, some positions⟩

def Text.bytePosition (source : Text) (offset : Nat) : Except String String.Pos.Raw := do
  let byte := match source.bytePositions with
    | some positions => positions[offset]?.join
    | none => if offset ≤ source.text.utf8ByteSize then some offset else none
  let some byte := byte | throw s!"invalid UTF-16 source offset {offset}"
  return ⟨byte⟩

def Text.slice (source : Text) (start stop : Nat) : Except String String := do
  if start > stop then throw "inverted source span"
  return (← source.bytePosition start).extract source.text (← source.bytePosition stop)

end ESTreeSource

end
