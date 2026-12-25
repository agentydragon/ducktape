module

public import EsmSplit.ESTree.Print

public section

/-!
# Authored spec comments

Places the spec's `comment:` text in the printed modules: a module comment above
the file, and binding annotation and anonymous-claim comments above the source
unit they describe. `ESTree.Print.commentBlock` writes the `//` lines.
`OutputCheck.checkLeading` admits exactly this text between items.
-/

namespace Debundle.Checker.SpecComments

structure Comments where
  /-- Output module path → module comment. -/
  modules : List (String × String) := []
  /-- `(source file, unit ordinal in that file, comment)`, in authored order. -/
  units : List (String × Nat × String) := []
  deriving Inhabited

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

end Debundle.Checker.SpecComments

end
