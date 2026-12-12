module

public import EsmSplit.ESTree.ClassSelf
public import EsmSplit.ESTree.Map
public import EsmSplit.ESTree.Node
public import EsmSplit.ESTreeUnits
public import NativeJs.Input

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
Module bindings can become imports during a move and are checked separately. -/
def compareNestedBindings (planned observed : Program) : Except String Unit := do
  let sites (program : Program) := do
    let nodes ← ESTreeUnits.nodes program
    let found ← nodes.foldlM (init := {}) fun found unit => binderSites found (Node.ofModuleItem unit.item)
    pure found.sites
  unless (← sites planned) == (← sites observed) do
    throw "nested binding resolution differs"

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
        return edits.insert span.start ⟨span, text⟩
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

/-- Read the authenticated UTF-16 span from the original UTF-8 file. -/
def Original.slice (original : Original) (start stop : Nat) : Except String String :=
  original.source.slice start stop

/-- Source range exposed when this callable is reflected. -/
def callableRange : Node → Option (Option Span)
  | .stmt (.declaration (.function_ f)) | .expr (.function_ f) | .expr (.arrow f) => some f.span
  | .stmt (.declaration (.class_ c)) | .expr (.class_ c) => some c.span
  | .property p => if p.method || p.kind != .init then some p.span else none
  | .classMember (.method m) => some m.span
  | _ => none

private partial def specifierEdits (source : Source) (node : Node) (edits : Array Edit) :
    Except String (Array Edit) := do
  if let .literal { span := some span, raw := some raw, .. } := node then
    if (← source.slice span.start span.stop) != raw then
      return edits.push ⟨span, raw⟩
  node.children.foldlM (init := edits) fun edits child => specifierEdits source child edits

private def editedText (source : Source) (span : Span) (edits : Array Edit) : Except String String := do
  let mut text := ""
  let mut cursor := span.start
  for edit in edits.qsort (fun a b => a.span.start < b.span.start) do
    unless cursor ≤ edit.span.start && edit.span.stop ≤ span.stop do
      throw "overlapping edits or edit outside callable range"
    text := text ++ (← source.slice cursor edit.span.start) ++ edit.text
    cursor := edit.span.stop
  return text ++ (← source.slice cursor span.stop)

/-- Render one authenticated range with its binding renames and rebased dynamic requests. -/
def Original.renderSlice (original : Original) (span : Span) (node : Node) : Except String String := do
  unless span.start < span.stop do throw "empty source range"
  let renames := original.renames.filter fun edit => span.start ≤ edit.span.start && edit.span.stop ≤ span.stop
  editedText original.source span (← specifierEdits original.source node renames)

/-- An outer callable's text covers every callable nested inside it. The structural
comparison checks the children's syntax as well. -/
private partial def callableTexts (source : Original) (planned : Bool) (node : Node)
    (texts : Array String) (requireVisible := false) : Except String (Array String) := do
  if let some range := callableRange node then
    let some span := range | throw "missing callable source range"
    unless span.start < span.stop do throw "empty callable source range"
    let text ← if planned then source.renderSlice span node else source.source.slice span.start span.stop
    return texts.push text
  if requireVisible then
    match node with
    | .expr (.unknown kind ..) | .stmt (.unknown kind ..) =>
      throw s!"unsupported {kind} may hide a callable; retain its entire module verbatim"
    | _ => pure ()
  node.children.foldlM (init := texts) fun texts child => callableTexts source planned child texts requireVisible

/-- Facts compared against physical input spelling, before any rename restoration.
The context includes the declaration, assignment, property key or default export
which can name an anonymous callable even when its own source is unchanged. -/
structure CallableUnit where
  texts : Array String
  context : ModuleItem

def unedited (text : String) : Original := ⟨Source.ofText text, #[]⟩

/-- Retain the full executable syntax, including inferred naming contexts.
Inline named exports can move their public name to a separate export list. -/
def executableItem (item : ModuleItem) : ModuleItem :=
  match item with
    | .exportNamed { declaration := some d, .. } => .statement (.declaration d)
    | .exportDefault (.function_ f) => if f.id.isSome then .statement (.declaration (.function_ f)) else item
    | .exportDefault (.class_ c) => if c.id.isSome then .statement (.declaration (.class_ c)) else item
    | _ => item

def physicalUnitSyntax (item : ModuleItem) : ModuleItem := comparableItem (executableItem item)

def Original.callableUnit (source : Original) (item : ModuleItem) : Except String (Option CallableUnit) := do
  let node := Node.ofModuleItem item
  let texts ← callableTexts source false node #[] (requireVisible := true)
  if texts.isEmpty then return none
  return some ⟨texts, physicalUnitSyntax item⟩

def compare (source : Original) (planned observed : Program) : Except String Unit := do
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
  let observedSource : Original := ⟨Source.ofText text, #[]⟩
  let texts (source : Original) (planned : Bool) (program : Program) :=
    program.body.foldlM (init := #[]) fun texts unit =>
      callableTexts source planned (Node.ofModuleItem unit.item) texts
  unless (← texts source true planned) == (← texts observedSource false observed) do
    throw "callable source text differs"
  compareNestedBindings planned observed

end ESTree.OutputCheck

end
