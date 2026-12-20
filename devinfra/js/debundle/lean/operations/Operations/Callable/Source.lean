module

public import Operations.Graph.Realization
public import EsmSplit.CoreJS.JSString
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.ESTreeSource
public import NativeJs.Input

public section

namespace EsmSplit.Approaches.Operations.CallableSource

open CoreJS ModuleFiles

/-- Numbering uses the function start (the opening parenthesis for a
method). Source text uses the full property, including its key and prefix.
A computed key can itself contain an earlier callable. -/
structure Site where
  part : Nat
  start : Nat
  span : ESTree.Span
  property : Bool

private partial def collect (unit : Nat) (node : ESTree.Node)
    (acc : Array Site) (owner : Option ESTree.Span := none) : Option (Array Site) := do
  if let .property p := node then
    if p.method || p.kind != .init then
      let .function_ f := p.value | none
      let span ← p.span
      let key ← collect unit (.ofKey p.key) acc
      return ← collect unit (.expr (.function_ f)) key (some span)
  let acc ← match node with
    | .stmt (.declaration (.function_ f)) | .expr (.function_ f) => do
      let site ← f.site
      let span ← f.span
      guard (f.opaqueCaptures.isSome && site.unit == unit && site.ranged && !site.scripted && !f.async && !f.generator)
      if let some outer := owner then
        guard (outer.start < span.start && span.stop == outer.stop)
      pure (acc.push ⟨site.part, span.start, owner.getD span, owner.isSome⟩)
    | .expr (.arrow _) => none
    | .stmt (.declaration (.class_ _)) | .expr (.class_ _) | .classMember _ => none
    | _ => pure acc
  node.children.foldlM (init := acc) fun a child => collect unit child a

/-- Independently require a unique start and the actual one-based part
at every lexical rank. A bad sibling cannot shift another site's number. -/
def sites? (unit : Nat) (item : ESTree.ModuleItem) : Option (Array Site) := do
  let entries ← collect unit (LinkedInput.numberedSyntax unit item) #[]
  let ordered := entries.qsort fun a b => a.start < b.start
  let mut prev := none
  for (site, i) in ordered.zipIdx do
    guard (site.part == i + 1 && site.start < site.span.stop)
    if let some last := prev then guard (last < site.start)
    prev := some site.start
  return ordered

def ranges? (unit : Nat) (item : ESTree.ModuleItem) : Option (Array ESTree.Span) :=
  (sites? unit item).map (·.map (·.span))

def slice? (text : String) (span : ESTree.Span) : Option String := do
  (ESTreeSource.ranges text |>.validate (some span)).toOption
  guard (span.start < span.stop)
  (JSString.ofUnits (((JSString.text text).units.drop span.start).take (span.stop - span.start))).toString?

structure Location where
  text : String
  node : ESTree.TopLevel

/-- Raw UTF-16 slices, never a rendering under the display table. -/
def raw? (loc : Location) (unit part : Nat) : Option String := do
  guard (part > 0)
  let spans ← ranges? unit loc.node.item
  slice? loc.text (← spans[part - 1]?)

private def reparsed? (text : String) (nodes : Array ESTree.TopLevel) : Option Unit := do
  let parsed ← (NativeJs.resolveSource text).toOption
  let actual ← (ESTreeUnits.checkedNodes parsed.program text).toOption
  guard (actual == nodes)

/-- A unique actual executable unit, not an output file-local ordinal.
Read the physical item before restoration; use restoration only to check
correspondence. Require the parser to reproduce both sets of ranges. -/
def locations? (input : GraphInput) (initial final : GraphState) (tree : Readback)
    (unit : Nat) : Option (Location × Location) := do
  let occurrences := final.checked.program.modules.flatMap fun m =>
    m.body.zipIdx.filterMap fun ((id, _), rank) => if id == unit then some (m.name, rank) else none
  let [(owner, rank)] := occurrences | none
  let file ← tree.files.get? owner
  let text ← file.sourceText
  let physical ← (ESTreeUnits.nodes file).toOption
  reparsed? text physical
  let restored ← (ESTreeUnits.nodes (GraphRealization.restore final owner file)).toOption
  let site ← (GraphRealization.locate initial final owner physical restored
    (LinkedInput.executableSlots physical) unit rank).toOption
  let [(source, _, _)] := input.files.toList.filter (fun f => f.1.name == site.val.source) | none
  let [origin] := initial.parts.toList.filter (fun p => p.file.name == site.val.source) | none
  guard (source.source == origin.file.source)
  reparsed? source.source source.nodes
  let original ← source.nodes[site.val.ordinal.toNat]?
  let located ← (initial.locateUnitSource (.ofNat unit)).toOption
  guard (original == located.node)
  let shown ← physical[site.val.slot]?
  return (⟨source.source, original⟩, ⟨text, shown⟩)

variable {input : GraphInput} {initial final : GraphState} {tree : Readback} {unit part : Nat}

structure Evidence (input : GraphInput) (initial final : GraphState) (tree : Readback)
    (unit part : Nat) where
  realization : GraphRealization.Checked input initial final tree
  original : Location
  emitted : Location
  found : locations? input initial final tree unit = some (original, emitted)
  text : String
  before : raw? original unit part = some text
  after : raw? emitted unit part = some text

theorem Evidence.exact (e : Evidence input initial final tree unit part) :
    ∃ src dst, locations? input initial final tree unit = some (src, dst) ∧
      raw? src unit part = some e.text ∧ raw? dst unit part = some e.text :=
  ⟨_, _, e.found, e.before, e.after⟩

theorem Evidence.unique (a b : Evidence input initial final tree unit part) :
    a.text = b.text := by
  have same : a.original = b.original :=
    congrArg Prod.fst (Option.some.inj (a.found.symm.trans b.found))
  have left := a.before
  rw [same, b.before] at left
  exact (Option.some.inj left).symm

/-- Use only inside physical readback. A successful syntax or planned
presentation check alone never supplies text evidence. -/
def check? (checked : GraphRealization.Checked input initial final tree) (unit part : Nat) :
    Option (Evidence input initial final tree unit part) :=
  match found : locations? input initial final tree unit with
  | none => none
  | some (src, dst) =>
    match before : raw? src unit part with
    | none => none
    | some text =>
      if after : raw? dst unit part = some text then
        some ⟨checked, src, dst, found, text, before, after⟩
      else none

end EsmSplit.Approaches.Operations.CallableSource

end
