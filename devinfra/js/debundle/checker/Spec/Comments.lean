module

public import Checker.Ownership.Claims
public import Checker.Spec.CommentPlacement

public section

namespace Debundle.Checker.SpecComments

open AuthoredSpec Resolved SelectorResolution

private def claimComment (m : SelectorCandidates.ModuleSpec) (selector : Nat) : Option String := do
  let pattern ← m.spec.sourceMatches[selector]?
  match pattern.kind with
  | .claimStatement comment => comment
  | .bindings _ => none

/-- Read the comments of every authored chunk. An annotation comment names one
member export of its module. Use the certified selector decisions to attach
comments to source units. -/
def ofAuthored {input : GraphInput} (authored : List (SelectorResolution.Checked input)) : Except String Comments := do
  let mut comments : Comments := {}
  for source in authored do
    let chunk := source.chunk
    for m in source.modules do
      let owner := m.canonicalPath.getD m.path
      if let some text := m.spec.comment then
        unless text.isEmpty do
          unless chunk.placement.ownership.owners.contains owner do
            throw s!"{m.path}: module comment has no emitted owner"
          comments := { comments with
            modules := comments.modules ++ [(moduleTarget chunk.file chunk.chunk owner, text)] }
      for (name, _) in ← AuthoredSpec.Yaml.entries m.spec.annotations do
        let rows := (List.range chunk.placement.ownership.units.size).filter fun i =>
          row chunk i == some (i, some owner) && (names chunk i).any (·.2 == name)
        let [i] := rows | throw s!"{m.path}: annotation {name} names {rows.length} members, expected one"
        if let some (_, text) := m.spec.bindingComments.find? (·.1 == name) then
          unless text.isEmpty do
            comments := { comments with units := comments.units ++ [(chunk.file, i, text)] }
    for hit in source.receipt.hits do
      if hit.target.names.isSome then continue
      let some m := source.modules.find? (fun m => m.canonicalPath.getD m.path == hit.target.owner)
        | throw s!"{hit.target.owner}: missing module for anonymous selector"
      if let some text := claimComment m hit.target.selectorIndex then
        unless text.isEmpty do
          comments := { comments with units := comments.units ++ [(chunk.file, hit.ordinal, text)] }
  return comments

end Debundle.Checker.SpecComments

end
