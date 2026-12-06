import NativeJs.Parser
import Selector.Match
import Selector.Project

open ESTree
open Selector.Match

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def failed {α : Type} (result : Except String α) : Bool :=
  match result with
  | .error _ => true
  | .ok _ => false

private def parseProgram (source : String) : IO Program :=
  IO.ofExcept (NativeJs.parse source)

private def firstTop (program : Program) : IO TopLevel := do
  match program.body[0]? with
  | some topLevel => pure topLevel
  | none => throw (IO.userError "expected a top-level item")

private def projectMatch (patternSource subjectSource : String) : IO (Option Selector.Alpha.State) := do
  let patternProgram ← parseProgram patternSource
  let subjectProgram ← parseProgram subjectSource
  let pattern ← IO.ofExcept (Selector.Project.pattern (← firstTop patternProgram))
  let subject ← IO.ofExcept (Selector.Project.subject (← firstTop subjectProgram))
  IO.ofExcept (Selector.Match.matchTree pattern subject .alpha {})

private partial def hasReference (subject : Subject) (name : String) : Bool :=
  match subject with
  | .identifier .reference actual => actual == name
  | .node _ _ _ children => children.any (hasReference · name)
  | _ => false

def main : IO Unit := do
  let some _ ← projectMatch
      "const selected = fn(ARGS);"
      "const target = fn(first, second);" |
    throw (IO.userError "ARGS did not align with call arguments")

  let some _ ← projectMatch
      "function readable(value) { STMT_LIST; return value; }"
      "function minified(x) { log('extra'); return x; }" |
    throw (IO.userError "STMT_LIST did not align with a function body")

  let some _ ← projectMatch
      "const selected = STR_LITERAL_MATCHING_RE('^asset-[0-9]+$');"
      "const target = 'asset-42';" |
    throw (IO.userError "compiled string regex did not match a decoded literal")

  let some _ ← projectMatch
      "const selected = AST_CONTAINS_STRING('needle');"
      "const target = wrap({value: 'needle'});" |
    throw (IO.userError "AST_CONTAINS_STRING did not find a nested string literal")

  let mismatch ← projectMatch
      "const selected = AST_CONTAINS_STRING('needle');"
      "const target = {'needle': 0};"
  check mismatch.isNone "AST_CONTAINS_STRING incorrectly counted a quoted property key"

  let some _ ← projectMatch "const selected = {x: EXPR};" "const target = {'x': value};" |
    throw (IO.userError "quoted and unquoted property names did not normalize")
  let some _ ← projectMatch "const selected = {1: EXPR};" "const target = {'1': value};" |
    throw (IO.userError "numeric and string property names did not normalize")

  let mismatch ← projectMatch "const selected = 1;" "const target = 1.0;"
  check mismatch.isNone "numeric literal raw forms were not kept distinct"

  let some _ ← projectMatch "function selected() { return selected; }"
      "function target() { return target; }" |
    throw (IO.userError "recursive function declaration name did not bind in its outer scope")

  let some _ ← projectMatch
      "function selected() { { let x = 0; use(x); } { let x = 1; use(x); } }"
      "function target() { { let a = 0; use(a); } { let b = 1; use(b); } }" |
    throw (IO.userError "sibling lexical scopes shared identifier mappings")

  let assignmentScope ← projectMatch
      "function selected() { { missing = 1; } use(missing); }"
      "function target() { { absent = 1; } use(other); }"
  check assignmentScope.isNone "assignment target did not share the function-scope reference mapping"

  let declarators ← projectMatch "let first = 1, DECLARATORS;" "let a = 1, b, c = 3;"
  check declarators.isSome "DECLARATORS did not match a run without initializers"

  let arrayHole ← parseProgram "const [ARRAY_ELEMENTS] = value;"
  check (failed (Selector.Project.pattern (← firstTop arrayHole)))
    "ARRAY_ELEMENTS was accepted in an array binding pattern position"

  let actualNameProgram ← parseProgram "EXPR();"
  let actualName ← IO.ofExcept (Selector.Project.subject (← firstTop actualNameProgram))
  check (hasReference actualName "EXPR") "subject projection interpreted source name EXPR as a hole"

  let unsupportedPredicate ← parseProgram "const selected = AST_CONTAINS_BINDING(Anchor);"
  let unsupportedResult := Selector.Project.pattern (← firstTop unsupportedPredicate)
  check (failed unsupportedResult) "unsupported AST_CONTAINS_BINDING was accepted"

  let candidatesProgram ← parseProgram "import { value } from './dependency.mjs'; function usable() {}"
  let candidates := Selector.Project.subjectCandidates candidatesProgram
  check (candidates.size == 2) "subject projection did not preserve each top-level candidate"
  check (failed (candidates[0]?.getD default |>.result)) "unsupported import did not retain its candidate error"
  check (!failed (candidates[1]?.getD default |>.result)) "unsupported import hid a projectable sibling"
