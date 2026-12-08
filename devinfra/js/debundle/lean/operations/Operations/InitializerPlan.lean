import Operations.SelectorOutput
import NativeJs.Parser

/-! Resolve one terminal initializer-body plan against the original chunk. The
result identifies a retained source declaration and its existing provider. The
terminal checker and publisher consume it after ordinary declaration placement. -/

namespace EsmSplit.Approaches.Operations.InitializerPlan

open AuthoredSpec ESTree

structure Plan where
  chunk : String
  owner : String
  helper : String
  matchSource : String
  /-- The selector's template-local binding, not the original source spelling. -/
  binding : String
  deriving Repr, BEq

structure Request where
  source : String
  target : String
  ordinal : FileUnitOrdinal
  helper : String
  binding : String
  deriving Repr, BEq

private def checkHelper (helper : String) : Except String Unit := do
  let invalid := s!"expected a module binding identifier for initializer helper, got {repr helper}"
  let program ← (NativeJs.parse s!"const {helper} = 0;").mapError fun _ => invalid
  let #[{ item := .statement (.declaration (.variable { declarations := #[{ id := .identifier id, .. }], .. })),
      .. }] := program.body | throw invalid
  unless id.name == helper do throw invalid

/-- The plan's match and binding are the same template and template-local
binding fields as an ordinary singleton source match. -/
def parse (text : String) : Except String Plan := do
  let yaml ← Yaml.parse text
  for (field, _) in ← Yaml.entries yaml do
    unless ["chunk", "owner", "helper", "match", "binding"].contains field do
      throw s!"initializer plan: unsupported field {repr field}"
  let chunk ← Yaml.getString yaml "chunk"
  let owner ← canonicalModulePath (← Yaml.getString yaml "owner")
  let helper ← Yaml.getString yaml "helper"
  let matchSource ← Yaml.getString yaml "match"
  let binding ← Yaml.getString yaml "binding"
  if chunk.isEmpty || matchSource.isEmpty || binding.isEmpty then
    throw "initializer plan: chunk, match and binding must be nonempty"
  checkHelper helper
  return { chunk, owner, helper, matchSource, binding }

/-- Use ordinary typed source-match resolution on a separate singleton input.
The result contributes no ownership or rename to the original placement. -/
def resolve (plan : Plan) (input : GraphInput) (placements : List Resolved.ChunkPlacement) :
    Except String Request := do
  let [chunk] := placements.filter (·.chunk == plan.chunk) |
    throw s!"initializer plan: expected one placement for chunk {plan.chunk}"
  let ownership := chunk.placement.ownership
  unless ownership.owners.contains plan.owner do
    throw s!"initializer plan: unknown owner {plan.chunk}::{plan.owner}"
  let some (source, _, _) := input.files.find? (·.1.name == chunk.file) |
    throw s!"initializer plan: source module {chunk.file} is not reached from the entry"
  if input.standIns.contains source.name then
    throw s!"initializer plan: source module {source.name} is an opaque stand-in"
  let match_ : SourceMatch := {
    matchSource := plan.matchSource
    kind := .bindings ⟨.local plan.binding, #[]⟩
  }
  let selection ← SelectorOutput.resolveChunk {
    chunk := plan.chunk
    program := source.ast
    sourceSha256 := some chunk.placement.sourceSha256
    modules := #[{ path := plan.owner, spec := { sourceMatches := #[match_] } }]
    importOrder := #[plan.owner]
  }
  let #[unit] := selection.ownership.units.filter (·.owner == some plan.owner) |
    throw "initializer plan: expected exactly one selected source unit"
  let some [(binding, _)] := selection.members[unit.ordinal]? |
    throw "initializer plan: expected exactly one selected source binding"
  let some retained := ownership.units[unit.ordinal]? |
    throw s!"initializer plan: source ordinal {unit.ordinal} is missing from the original placement"
  unless retained.ordinal == unit.ordinal && retained.owner.isNone do
    throw s!"initializer plan: source ordinal {unit.ordinal} must be retained in {source.name}"
  let some { item := .statement (.declaration (.variable { declarations := #[
      { id := .identifier id, init := some (.call ..), .. }], .. })), .. } := source.nodes[unit.ordinal]? |
    throw s!"initializer plan: source ordinal {unit.ordinal} is not a local call initializer"
  unless id.name == binding do throw "initializer plan: selector binding differs from the source declaration"
  return {
    source := source.name
    target := Resolved.moduleTarget source.name plan.chunk plan.owner
    ordinal := FileUnitOrdinal.ofNat unit.ordinal
    helper := plan.helper
    binding
  }

end EsmSplit.Approaches.Operations.InitializerPlan
