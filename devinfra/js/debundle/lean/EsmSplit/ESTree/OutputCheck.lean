import EsmSplit.ESTree.ClassSelf
import EsmSplit.ESTree.Map
import EsmSplit.ESTree.Node
import EsmSplit.ESTreeSource
import EsmSplit.ESTreeUnits
import NativeJs.Input

/-! Compare the planned and reread JavaScript without encoding either tree as JSON.
Binding resolution is checked separately when the reread tree is lowered. -/

namespace ESTree.OutputCheck

open ESTreeSource (Text)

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

private structure Edit where
  span : Span
  text : String

/-- Original text and the binding-resolved edits shared by all modules emitted from it. -/
structure Original where
  private source : Text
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
  let index := Text.ofText source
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

private partial def specifierEdits (source : Text) (node : Node) (edits : Array Edit) :
    Except String (Array Edit) := do
  if let .literal { span := some span, raw := some raw, .. } := node then
    if (← source.slice span.start span.stop) != raw then
      return edits.push ⟨span, raw⟩
  node.children.foldlM (init := edits) fun edits child => specifierEdits source child edits

private def editedText (source : Text) (span : Span) (edits : Array Edit) : Except String String := do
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
    (texts : Array String) : Except String (Array String) := do
  if let some range := callableRange node then
    let some span := range | throw "missing callable source range"
    unless span.start < span.stop do throw "empty callable source range"
    let text ← if planned then source.renderSlice span node else source.source.slice span.start span.stop
    return texts.push text
  node.children.foldlM (init := texts) fun texts child => callableTexts source planned child texts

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
  let observedSource : Original := ⟨Text.ofText text, #[]⟩
  let texts (source : Original) (planned : Bool) (program : Program) :=
    program.body.foldlM (init := #[]) fun texts unit =>
      callableTexts source planned (Node.ofModuleItem unit.item) texts
  unless (← texts source true planned) == (← texts observedSource false observed) do
    throw "callable source text differs"

end ESTree.OutputCheck
