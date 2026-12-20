module

public import EsmSplit.ESTree.Print
public import Operations.Selector.Resolution

public section

/-!
# Authored spec comments

Places the spec's `comment:` text in the printed modules: a module comment above
the file, and binding annotation and anonymous-claim comments above the source
unit they describe. Placement reads the certified selector decisions
(`SelectorResolution.Checked`), never names in the emitted text. The printer
writes `//` lines (`ESTree.Print.commentBlock`) and the reread check
(`OutputCheck.checkLeading`) admits exactly this text between items.
-/

namespace EsmSplit.Approaches.Operations.SpecComments

open AuthoredSpec Resolved SelectorResolution

structure Comments where
  /-- Output module path → module comment. -/
  modules : List (String × String) := []
  /-- `(source file, unit ordinal in that file, comment)`, in authored order. -/
  units : List (String × Nat × String) := []
  deriving Inhabited

private def claimComment (m : SelectorCandidates.ModuleSpec) (selector : Nat) : Option String := do
  let pattern ← m.spec.sourceMatches[selector]?
  match pattern.kind with
  | .claimStatement _ comment => comment
  | .bindings _ => none

/-- Read the comments of every authored chunk. An annotation comment names one
member export of its module, as the resolver requires. -/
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

/-- The text before each body item of one printed module. `units` lists the
module's source units as `(global unit id, body index)`; `offset` is the global
id of the source file's first unit. A module comment is followed by a blank line. -/
def leading (comments : Comments) (file module : String) (offset : Nat) (units : List (Nat × Nat)) :
    Array (Nat × String) := Id.run do
  let mut result := #[]
  for (name, text) in comments.modules do
    if name == module then result := result.push (0, ESTree.Print.commentBlock text ++ "\n")
  for (id, index) in units do
    if id < offset then continue
    for (source, ordinal, text) in comments.units do
      if source == file && ordinal == id - offset then
        result := result.push (index, ESTree.Print.commentBlock text)
  return result

end EsmSplit.Approaches.Operations.SpecComments

end
