module

public import EsmSplit.ESTreeUnits
public import Lean.Data.Lsp.Utf16
public import NativeJs.Parser
public import NativeJs.Resolve

public section

namespace NativeJs

structure ConstructorSite where
  unit : Nat
  occurrence : Nat
  offset : Nat
  line : Nat
  column : Nat
  deriving Lean.ToJson

/-- Add physical unit, line and UTF-16 column data to parser-recorded offsets. -/
def constructorSitesFromOffsets (source : String) (units : Array ESTree.TopLevel)
    (offsets : Array Nat) : Except String (Array ConstructorSite) := do
  if offsets.isEmpty then return #[]
  let mut unit := 0
  let mut occurrence := 0
  let mut next := 0
  let mut offset := 0
  let mut line := 1
  let mut column := 1
  let mut prevCR := false
  let mut sites := #[]
  for c in source do
    if offsets[next]? == some offset then
      repeat
        let some node := units[unit]? | throw "constructor offset outside source units"
        let span := match (ESTreeUnits.declarators node)[0]? with
          | some d => d.span
          | none => node.span
        let some span := span | throw "source unit has no range"
        if offset < span.start then throw "constructor offset between source units"
        if offset < span.stop then break
        unit := unit + 1
        occurrence := 0
      sites := sites.push { unit, occurrence, offset, line, column }
      next := next + 1
      if next == offsets.size then return sites
      occurrence := occurrence + 1
    let width := (Lean.Char.utf16Size c).toNat
    offset := offset + width
    if c == '\r' || c == '\n' || c == '\u2028' || c == '\u2029' then
      unless prevCR && c == '\n' do line := line + 1
      column := 1
    else
      column := column + width
    prevCR := c == '\r'
  throw "unconsumed constructor offsets"

/-- Recover constructor keyword positions from this physical file. Unit numbering
is local to the file: mapping an emitted unit back to the source is a separate
obligation of a placement certificate. Lines and UTF-16 columns start at one. -/
def constructorSites (source : String) : Except String (Array ConstructorSite) := do
  let (parsed, offsets) ← parseWithConstructorOffsets source
  let resolved ← resolve parsed
  constructorSitesFromOffsets source (← ESTreeUnits.nodes resolved.program) offsets

end NativeJs

end
