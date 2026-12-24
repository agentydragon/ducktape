module

public import EsmSplit.ESTree.ClassSelf
public import EsmSplit.ESTree.Map
public import EsmSplit.ESTree.Node
public import EsmSplit.ESTreeUnits
public import NativeJs.Input
import NativeJs.Lexer

public section

/-! Compare the planned and reread JavaScript without encoding either tree as JSON.
Check nested binding identities here and resolve module bindings when the reread tree is lowered. -/

namespace ESTree.OutputCheck

private def comparableLiteral (literal : Literal) : Literal :=
  let key := match literal.key, literal.value with
    | none, some (.string s) => some ("s:" ++ s)
    | key, _ => key
  let value := if key.any (·.startsWith "s16:") then none else literal.value
  { literal with raw := none, span := none, key, value }

private def comparableItem (item : ModuleItem) : ModuleItem :=
  Id.run <| Map.moduleItem {
    span := fun _ => none
    identifier := fun id => { name := id.name }
    literal := comparableLiteral
    templateElement := fun tagged t =>
      if tagged || !t.cookedWellFormed then t else { t with raw := "" }
    function := fun f => pure { f with opaqueCaptures := none, site := none }
    taggedQuasi := fun t => pure { t with templateBinding := none }
  } item

private structure CanonicalBinderIndex where
  index : Nat
  deriving BEq

private structure NestedBindingSite where
  identifierPosition : Nat
  binder : CanonicalBinderIndex
  deriving BEq

private structure BinderSites where
  nextSite : Nat := 0
  numbers : Std.HashMap Nat CanonicalBinderIndex := {}
  sites : Array NestedBindingSite := #[]

private partial def binderSites (found : BinderSites) (node : Node) : Except String BinderSites := do
  match node with
  | .identifier id =>
    let next := { found with nextSite := found.nextSite + 1 }
    if id.binding != some .nested then return next
    let some binder := id.binder | throw s!"nested identifier `{id.name}` has no binder"
    let (index, numbers) := match found.numbers[binder]? with
      | some index => (index, found.numbers)
      | none =>
        let index : CanonicalBinderIndex := ⟨found.numbers.size⟩
        (index, found.numbers.insert binder index)
    return { next with numbers := numbers, sites := found.sites.push ⟨found.nextSite, index⟩ }
  | _ => node.children.foldlM binderSites found

/-- With matching syntax, nested identifiers must occur at the same sites and
induce the same partition into bindings. Number by first occurrence across
the whole output module because a split can change the parser's binder IDs.
Module bindings can become imports during a move and are checked separately.
Return the reread program with the same declaration units used for the check. -/
def compareNestedBindings (planned observed : Program) : Except String Program := do
  let sites (nodes : Array TopLevel) := do
    let found ← nodes.foldlM (init := {}) fun found unit => binderSites found (Node.ofModuleItem unit.item)
    pure found.sites
  let expected ← sites (← ESTreeUnits.nodes planned)
  let units ← ESTreeUnits.nodes observed
  unless expected == (← sites units) do
    throw "nested binding resolution differs"
  return { observed with body := units }

private structure Source where
  text : String
  /-- Byte positions indexed by UTF-16 offset. ASCII uses the identity map. -/
  bytePositions : Option (Array (Option Nat))

private def Source.ofText (text : String) : Source := Id.run do
  if text.utf8ByteSize == text.length then return ⟨text, none⟩
  let mut positions := #[some 0]
  let mut bytes := 0
  for c in text do
    if c.toNat > 0xffff then positions := positions.push none
    bytes := bytes + c.utf8Size
    positions := positions.push (some bytes)
  return ⟨text, some positions⟩

private def Source.bytePosition (source : Source) (offset : Nat) : Except String String.Pos.Raw := do
  let byte := match source.bytePositions with
    | some positions => positions[offset]?.join
    | none => if offset ≤ source.text.utf8ByteSize then some offset else none
  let some byte := byte | throw s!"invalid UTF-16 source offset {offset}"
  return ⟨byte⟩

private def Source.slice (source : Source) (start stop : Nat) : Except String String := do
  if start > stop then throw "inverted source span"
  return (← source.bytePosition start).extract source.text (← source.bytePosition stop)

private structure Edit where
  span : Span
  text : String
  resolver : Bool

/-- Original text and the binding-resolved edits shared by all modules emitted from it. -/
structure Original where
  private source : Source
  private renames : Array Edit

/-- `classSelf` is the inner class binding of the unit holding `node`, if any. -/
private partial def renameEdits (renames : List (String × String)) (classSelf : Option ClassSelf.Binding) (node : Node)
    (edits : Std.TreeMap Nat Edit) : Except String (Std.TreeMap Nat Edit) := do
  if let .identifier id := node then
    if id.binding == some .module || ClassSelf.references classSelf id then
      if let some text := renames.lookup id.name then
        let some span := id.span | throw s!"missing source range for binding {id.name}"
        return edits.insert span.start ⟨span, text, false⟩
  node.children.foldlM (init := edits) fun edits child => renameEdits renames classSelf child edits

/-- The parse of an original source that `original` needs for binding renames. -/
def parseOriginal (source : String) : Except String NativeJs.ResolvedProgram :=
  NativeJs.resolveSource source (identifierSpans := true)

/-- `original`, with `parsed` giving `parseOriginal source` when renames need it. -/
def originalOf (source : String) (renames : List (String × String))
    (parsed : Unit → Except String NativeJs.ResolvedProgram) : Except String Original := do
  let index := Source.ofText source
  if renames.isEmpty then return ⟨index, #[]⟩
  let resolved ← parsed ()
  let edits ← resolved.program.body.foldlM (init := {}) fun edits unit =>
    renameEdits renames (ClassSelf.ofItem unit.item) (Node.ofModuleItem unit.item) edits
  return ⟨index, edits.toArray.map Prod.snd⟩

def original (source : String) (renames : List (String × String)) : Except String Original :=
  originalOf source renames fun _ => parseOriginal source

private def callableRange : Node → Option (Option Span)
  | .stmt (.declaration (.function_ f)) | .expr (.function_ f) | .expr (.arrow f) => some f.span
  | .stmt (.declaration (.class_ c)) | .expr (.class_ c) => some c.span
  | .property p => if p.method || p.kind != .init then some p.span else none
  | .classMember (.method m) => some m.span
  | _ => none

private partial def specifierEdits (source : Source) (node : Node) (edits : Array Edit) :
    Except String (Array Edit) := do
  if let .expr (.importCall (.literal { span := some span, raw := some raw, .. }) none) := node then
    if (← source.slice span.start span.stop) != raw then
      return edits.push ⟨span, raw, false⟩
  -- The generated resolver member keeps the original URL property's span.
  if let .expr (.call (.member { object := .metaProperty { name := "import", .. } { name := "meta", .. }, property := .identifier { name := "resolve", span := some span, .. }, optional := false })
      #[.expr (.literal { value := some (.string path), span := none, .. })] false) := node then
    if (← source.slice span.start span.stop) == "url" then
      return edits.push ⟨span, "resolve(" ++ (Lean.Json.str path).compress ++ ")", true⟩
  node.children.foldlM (init := edits) fun edits child => specifierEdits source child edits

private def Original.edits (original : Original) (span : Span) (node : Node) : Except String (Array Edit) := do
  unless span.start < span.stop do throw "empty source range"
  let renames := original.renames.filter fun edit => span.start ≤ edit.span.start && edit.span.stop ≤ span.stop
  let edits ← specifierEdits original.source node renames
  return edits.qsort (fun a b => a.span.start < b.span.start)

/-- Render one authenticated range with its binding renames and rebased dynamic requests. -/
def Original.renderSlice (original : Original) (span : Span) (node : Node) : Except String String := do
  let mut text := ""
  let mut cursor := span.start
  for edit in ← original.edits span node do
    unless cursor ≤ edit.span.start && edit.span.stop ≤ span.stop do
      throw "overlapping edits or edit outside callable range"
    text := text ++ (← original.source.slice cursor edit.span.start) ++ edit.text
    cursor := edit.span.stop
  return text ++ (← original.source.slice cursor span.stop)

/-- An outer callable's text covers every callable nested inside it. The structural
comparison checks the children's syntax as well. -/
private partial def callables (node : Node) (found : Array (Span × Node)) : Except String (Array (Span × Node)) := do
  if let some range := callableRange node then
    let some span := range | throw "missing callable source range"
    unless span.start < span.stop do throw "empty callable source range"
    return found.push (span, node)
  node.children.foldlM (init := found) fun acc child => callables child acc

private def singleToken (text : String) : Except String NativeJs.TokenKind := do
  let (token, _) ← NativeJs.scan (.start text) false
  unless token.byteStart == 0 && token.byteStop == text.utf8ByteSize do
    throw "callable edit spans more than one token or includes trivia"
  return token.kind

/-- Consume the physical text directly. Every edit must replace a single token on
both sides. In particular, a specifier range cannot swallow grouping or comments. -/
private def Original.matchesSlice (original : Original) (span : Span) (node : Node) (text : String) :
    Except String Bool := do
  let mut rest := text.toSlice
  let mut cursor := span.start
  for edit in ← original.edits span node do
    let gap ← original.source.slice cursor edit.span.start
    let some tail := (rest.dropPrefix? gap).bind (·.dropPrefix? edit.text) | return false
    let before ← original.source.slice edit.span.start edit.span.stop
    if edit.resolver then
      unless before == "url" do return false
    else match ← singleToken before, ← singleToken edit.text with
      | .word _, .word _ => pure ()
      | .literal a, .literal b =>
        unless a.string?.isSome && b.string?.isSome && a.string? != b.string? do return false
      | _, _ => return false
    rest := tail
    cursor := edit.span.stop
  return rest == (← original.source.slice cursor span.stop).toSlice

/-- Check the physical reread before returning its declaration units for linking. -/
def compare (source : Original) (planned observed : Program) : Except String Program := do
  unless planned.sourceType == observed.sourceType && planned.hashbang == observed.hashbang do
    throw "module header differs"
  let items := fun (units : Array TopLevel) => units.map (fun unit => comparableItem unit.item)
  let expected := items planned.body
  let actual := items observed.body
  unless expected == actual do
    let units ← ESTreeUnits.nodes observed
    unless units.size > observed.body.size && items (← ESTreeUnits.nodes planned) == items units do
      let first := (List.range (min expected.size actual.size)).find? fun i => expected[i]? != actual[i]?
      throw s!"module syntax differs at statement {first.getD (min expected.size actual.size)}"
  let some text := observed.sourceText | throw "missing reread source text"
  let observedSource := Source.ofText text
  let ranges (program : Program) :=
    program.body.foldlM (init := #[]) fun found unit => callables (Node.ofModuleItem unit.item) found
  let plannedRanges ← ranges planned
  let observedRanges ← ranges observed
  unless plannedRanges.size == observedRanges.size do throw "callable source text differs"
  for (span, node) in plannedRanges, (actual, _) in observedRanges do
    unless ← source.matchesSlice span node (← observedSource.slice actual.start actual.stop) do
      throw "callable source text differs"
  compareNestedBindings planned observed

/-- The text between the top-level items of a reread module, outside any item: before each
item (after the hashbang), and after the last. -/
private def gaps (observed : Program) : Except String (Array String × String) := do
  let some text := observed.sourceText | throw "missing reread source text"
  let source := Source.ofText text
  let mut cursor := 0
  let mut found := #[]
  for top in observed.body do
    let some span := top.span | throw "reread item has no source range"
    found := found.push (← source.slice cursor span.start)
    cursor := span.stop
  let rest := ((← source.bytePosition cursor).extract text text.rawEndPos)
  let unbanged := match observed.hashbang, found[0]? with
    | some bang, some first => found.set! 0 (first.dropPrefix bang).toString
    | _, _ => found
  return (unbanged, rest)

/-- Check that the gaps of a reread module hold exactly the `leading` text planned before
each body item and only whitespace elsewhere. Comments never change the parse, so
`compare` cannot see them; this keeps an injected, dropped or altered comment from
passing as the planned module. -/
def checkLeading (planned observed : Program) (leading : Array (Nat × String)) : Except String Unit := do
  unless leading.all (·.1 < planned.body.size) do throw "leading text targets a missing item"
  unless planned.body.size == observed.body.size do
    if leading.isEmpty then return
    throw "cannot place comments: reread item count differs"
  let (found, rest) ← gaps observed
  for (gap, i) in found.zipIdx do
    let expected := String.join ((leading.toList.filter (·.1 == i)).map (·.2))
    unless gap.trimAscii.toString == expected.trimAscii.toString do
      throw s!"text before statement {i} differs from the planned comments"
  unless rest.trimAscii.isEmpty do throw "unexpected text after the last statement"

end ESTree.OutputCheck

end
