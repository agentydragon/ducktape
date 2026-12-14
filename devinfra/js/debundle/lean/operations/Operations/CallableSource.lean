module

public import Operations.GraphRealization
public import EsmSplit.CoreJS.JSString
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.ESTreeSource
public import NativeJs.Input

public section

namespace EsmSplit.Approaches.Operations.CallableSource

open CoreJS ModuleFiles

/-- The whole unit must admit the linker's lexical numbering. Do not
use the compact-fixture fallback or treat method bodies as functions. -/
private partial def collect (unit : Nat) (node : ESTree.Node)
    (acc : Array (Nat × ESTree.Span)) : Option (Array (Nat × ESTree.Span)) := do
  let acc ← match node with
    | .stmt (.declaration (.function_ f)) | .expr (.function_ f) => do
      let site ← f.site
      let span ← f.span
      guard (f.opaqueCaptures.isSome && site.unit == unit && site.ranged && !site.scripted && !f.async && !f.generator)
      pure (acc.push (site.part, span))
    | .expr (.arrow _) => none
    | .property p => do
      guard (!p.method && p.kind == .init)
      pure acc
    | .stmt (.declaration (.class_ _)) | .expr (.class_ _) | .classMember _ => none
    | _ => pure acc
  node.children.foldlM (init := acc) fun a child => collect unit child a

/-- Independently require a unique start and the actual one-based part
at every lexical rank. A bad sibling cannot shift another site's number. -/
def ranges? (unit : Nat) (item : ESTree.ModuleItem) : Option (Array ESTree.Span) := do
  let entries ← collect unit (LinkedInput.numberedSyntax unit item) #[]
  let ordered := entries.qsort fun a b => a.2.start < b.2.start
  let mut spans := #[]
  for ((part, span), i) in ordered.zipIdx do
    guard (part == i + 1 && span.start < span.stop)
    if let some prev := spans.back? then guard (prev.start < span.start)
    spans := spans.push span
  return spans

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

def parse? (text : String) : Option (Array ESTree.TopLevel) := do
  let parsed ← (NativeJs.resolveSource text).toOption
  (ESTreeUnits.checkedNodes parsed.program text).toOption

private structure Candidate where
  src : Location
  dst : Location
  original : Array ESTree.TopLevel
  physical : Array ESTree.TopLevel

/-- A unique actual executable unit, not an output file-local ordinal.
Read the physical item before restoration; use restoration only to check
correspondence. Both files still need to be authenticated. -/
private def candidate? (input : GraphInput) (initial final : GraphState) (tree : Readback)
    (unit : Nat) : Option Candidate := do
  let occurrences := final.checked.program.modules.flatMap fun m =>
    m.body.zipIdx.filterMap fun ((id, _), rank) => if id == unit then some (m.name, rank) else none
  let [(owner, rank)] := occurrences | none
  let file ← tree.files.get? owner
  let text ← file.sourceText
  let physical ← (ESTreeUnits.nodes file).toOption
  let restored ← (ESTreeUnits.nodes (GraphRealization.restore final owner file)).toOption
  let site ← (GraphRealization.locate initial final owner physical restored
    (LinkedInput.executableSlots physical) unit rank).toOption
  let [(source, _, _)] := input.files.toList.filter (fun f => f.1.name == site.val.source) | none
  let [origin] := initial.parts.toList.filter (fun p => p.file.name == site.val.source) | none
  guard (source.source == origin.file.source)
  let original ← source.nodes[site.val.ordinal.toNat]?
  let located ← (initial.locateUnitSource (.ofNat unit)).toOption
  guard (original == located.node)
  let shown ← physical[site.val.slot]?
  return ⟨⟨source.source, original⟩, ⟨text, shown⟩, source.nodes, physical⟩

/-- The uncached specification requires the parser to reproduce both sets of ranges. -/
def locations? (input : GraphInput) (initial final : GraphState) (tree : Readback)
    (unit : Nat) : Option (Location × Location) := do
  let c ← candidate? input initial final tree unit
  guard ((← parse? c.src.text) == c.original)
  guard ((← parse? c.dst.text) == c.physical)
  return (c.src, c.dst)

variable {input : GraphInput} {initial final : GraphState} {tree : Readback} {unit part : Nat}

/-- A cache may miss, but every hit must give the parser result for these exact bytes. -/
abbrev Lookup := (text : String) → Option {nodes // parse? text = some nodes}

def cachedLocations? (lookup : Lookup) (input : GraphInput) (initial final : GraphState)
    (tree : Readback) (unit : Nat) :
    Option {pair // locations? input initial final tree unit = some pair} := do
  match found : candidate? input initial final tree unit with
  | none => none
  | some c =>
    let ⟨src, before⟩ ← lookup c.src.text
    let ⟨dst, after⟩ ← lookup c.dst.text
    if ok : (src == c.original) = true ∧ (dst == c.physical) = true then
      return ⟨(c.src, c.dst), by simp [locations?, found, before, after, ok.1, ok.2, guard]⟩
    else none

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

def checkAt? (checked : GraphRealization.Checked input initial final tree) (unit part : Nat)
    (src dst : Location) (found : locations? input initial final tree unit = some (src, dst)) :
    Option (Evidence input initial final tree unit part) :=
  match before : raw? src unit part with
  | none => none
  | some text =>
    if after : raw? dst unit part = some text then
      some ⟨checked, src, dst, found, text, before, after⟩
    else none

/-- Use only inside physical readback. A successful syntax or planned
presentation check alone never supplies text evidence. -/
def check? (checked : GraphRealization.Checked input initial final tree) (unit part : Nat) :
    Option (Evidence input initial final tree unit part) :=
  match found : locations? input initial final tree unit with
  | none => none
  | some (src, dst) => checkAt? checked unit part src dst found

theorem check_of_locations (checked : GraphRealization.Checked input initial final tree)
    {src dst : Location} (found : locations? input initial final tree unit = some (src, dst)) :
    check? checked unit part = checkAt? checked unit part src dst found := by
  unfold check?
  split
  · rename_i h
    rw [found] at h
    contradiction
  · rename_i _ _ h
    obtain ⟨rfl, rfl⟩ := Prod.mk.inj (Option.some.inj (h.symm.trans found))
    rfl

end EsmSplit.Approaches.Operations.CallableSource

end
