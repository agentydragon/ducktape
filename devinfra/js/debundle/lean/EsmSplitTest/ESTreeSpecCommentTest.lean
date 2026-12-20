module

import EsmSplit.ESTree.Print
import NativeJs.Input

/-! Authored spec comments: the `//` block format, and the reread check that admits
exactly the planned comments between items. -/

open ESTree ESTree.OutputCheck

private def check (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

private def parse (text : String) : IO Program :=
  (·.program) <$> IO.ofExcept (NativeJs.resolveSource text)

private def blockFormat : IO Unit := do
  check (Print.commentBlock "one line" == "// one line\n") "single line"
  check (Print.commentBlock "Line one.\n\nLine three.   \nLine four." ==
    "// Line one.\n//\n// Line three.\n// Line four.\n") "paragraphs and trailing whitespace"
  check (Print.commentBlock "ends */ here" == "// ends */ here\n") "`*/` stays verbatim in a line comment"
  check (Print.commentBlock "kept\n\n" == "// kept\n") "a `|` scalar's trailing newline adds no line"
  -- Every ECMAScript line terminator starts a new `//` line: no text can end the comment early.
  check (Print.commentBlock "a\rb\r\nc\u2028d\u2029e" == "// a\n// b\n// c\n// d\n// e\n") "line terminators"

/-- A source with three items, printed with the planned blocks, rereads to the
same items, and the gaps hold exactly the planned text. -/
private def reread : IO Unit := do
  let items := ["import {x} from \"./x.mjs\";", "const a = x + 1;", "export {a};"]
  let planned ← parse (String.join (items.map (· ++ "\n")))
  let leading : Array (Nat × String) :=
    #[(0, Print.commentBlock "Module.\n\nSecond paragraph." ++ "\n"), (1, Print.commentBlock "Binding */ a.")]
  let print (blocks : Array (Nat × String)) : String :=
    String.join (items.zipIdx.map fun (item, i) =>
      String.join ((blocks.toList.filter (·.1 == i)).map (·.2)) ++ item ++ "\n")
  let printed ← parse (print leading)
  discard <| IO.ofExcept (checkLeading planned printed leading)
  -- `*/` inside a line comment does not reopen code.
  check (printed.body.size == planned.body.size) "comment text changed the parse"
  let refuse (label text : String) : IO Unit := do
    let observed ← parse text
    if (checkLeading planned observed leading).isOk then
      throw (IO.userError s!"accepted {label}")
  refuse "an altered comment" ((print leading).replace "Binding" "Changed")
  refuse "a dropped comment" (print #[leading[0]!])
  refuse "an injected comment" (print (leading.push (2, "// not from the spec\n")))
  refuse "an injected block comment" (print (leading.push (2, "/* not from the spec */\n")))
  refuse "trailing text" (print leading ++ "// after\n")
  -- With no planned comments, any comment between items is refused.
  let bare ← parse (print #[])
  discard <| IO.ofExcept (checkLeading planned bare #[])
  check (!(checkLeading planned printed #[]).isOk) "accepted comments that were not planned"

public def main : IO Unit := do
  blockFormat
  reread
