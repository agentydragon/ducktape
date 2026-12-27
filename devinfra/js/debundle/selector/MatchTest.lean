module

import Selector.Match

public section

open Selector.Match Selector.Alpha Selector.Align

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def pattern : ResolvedPattern := .node (.list .arguments) #[
  .item (.identifier .reference "fn"), .gap, .item (.identifier .reference "arg"),
  .item (.identifier .reference "arg")]

private def subject := Subject.node (.list .arguments) #[
  .identifier .reference "f", .identifier .reference "x", .identifier .reference "y",
  .identifier .reference "y"]

def main : IO Unit := do
  let .ok (some result) := matchTree pattern subject .alpha { free := ["fn", "arg"] } |
    throw (IO.userError "matching with gap failed")
  check (result.seen.lookup "fn" == some (some "f")) "callee not recorded"
  check (result.seen.lookup "arg" == some (some "y")) "backtracking binding not recorded"
  -- The x,y branch fails before y,y succeeds. The z,z alternative must
  -- not replace that first success. Roll back bindings but not work.
  let repeated : ResolvedPattern := .identifier .reference "arg"
  let pairs : ResolvedPattern := .node (.list .arguments) #[
    .gap, .item repeated, .item repeated, .gap]
  let findPair (names : Array String) := matchTreeM pairs
    (.node (.list .arguments) (names.map fun name => .identifier .reference name))
    .alpha { free := ["arg"] }
  let .ok (some _) := (findPair #["y", "y"]).run' 4 |
    throw (IO.userError "first pair should fit the small budget")
  let search := findPair #["x", "y", "y", "z", "z"]
  match search.run' 4 with
  | .error "selector nested alignment budget exhausted" => pure ()
  | _ => throw (IO.userError "backtracking refunded alignment work")
  let some pair ← IO.ofExcept (search.run' 100) | throw (IO.userError "backtracking lost the pair")
  check (pair.seen.lookup "arg" == some (some "y")) "expected the first matching pair"
  check (((matchTree pattern subject .alpha {}).toOption.bind id).isSome) "alpha mode rejected renamed identifiers"
  let hole : ResolvedPattern := .any .expression
  check ((matchTree hole (.node .empty #[]) .alpha {}).toOption == some none)
    "expression hole matched a statement"
  let literal : ResolvedPattern := .identifier .literal "open"
  check ((matchTree literal (.identifier .literal "close") .alpha {}).toOption == some none)
    "property name alpha-renamed"
  let nested := Subject.node .array #[.literal (.string "needle")]
  check (((matchTree (.containsString "needle") nested .alpha {}).toOption.bind id).isSome)
    "subtree string predicate missed the literal"
  check ((matchTree (.containsString "needle") (.literal (.string "other")) .alpha {}).toOption == some none)
    "subtree string predicate accepted a different literal"
  let regex ← IO.ofExcept (Debundle.SelectorRegex.compile "^name-[0-9]+$")
  check (((matchTree (.stringRegex regex) (.literal (.string "name-42")) .alpha {}).toOption.bind id).isSome)
    "regex predicate missed a matching string"
  check ((matchTree (.stringRegex regex) (.literal (.string "name-x")) .alpha {}).toOption == some none)
    "regex predicate accepted a different string"
  check ((matchTree (.stringRegex regex) (.literal (.number "42")) .alpha {}).toOption == some none)
    "regex predicate accepted a non-string literal"
  -- Nullable nested repetitions can exhaust a search even on an empty
  -- literal. Do not quietly discard that candidate as a non-match.
  let costly ← IO.ofExcept (Debundle.SelectorRegex.compile "((a?){1024}){1024}")
  match matchTree (.stringRegex costly) (.literal (.string "")) .alpha {} with
  | .error "regex match exceeded the matcher work budget" => pure ()
  | _ => throw (IO.userError "selector did not propagate regex exhaustion")
  let actual := Subject.identifier .reference "actual" (anchorEligible := true)
  let reference := Subject.node .array #[actual]
  let .ok (some referenced) := matchTree (.containsBinding .expression ⟨"Anchor", "actual"⟩) reference
      .alpha { free := ["Anchor"] } | throw (IO.userError "binding predicate missed the reference")
  check (referenced.seen.lookup "Anchor" == some (some "actual")) "anchor binding not recorded"
  let declaration := Subject.node .functionExpr #[.identifier .binding "actual"]
  check ((matchTree (.containsBinding .expression ⟨"Anchor", "actual"⟩) declaration .alpha {}).toOption == some none)
    "binding predicate counted a declaration as a reference"
  let list := Subject.node (.list .body) #[
    .node (.expressionStmt none) #[actual],
    .node .empty #[]]
  let rest : ResolvedPattern := .node (.list .body) #[.gap]
  check (((matchTree (.listContainsBinding ⟨"Anchor", "actual"⟩ rest) list .alpha {}).toOption.bind id).isSome)
    "statement-list binding predicate did not inspect the complete list"
  check ((matchTree (.listContainsBinding ⟨"Anchor", "missing"⟩ rest) list .alpha {}).toOption == some none)
    "statement-list binding predicate accepted a missing reference"
  let fixed : ResolvedPattern := .node (.expressionStmt none) #[.item (.identifier .reference "Anchor")]
  let guarded : ResolvedPattern := .node (.list .body) #[.item fixed, .gap]
  check (((matchTree (.listContainsBinding ⟨"Anchor", "actual"⟩ guarded) list .alpha {}).toOption.bind id).isSome)
    "statement-list predicate did not inspect the pinned part of the list"
  let template := Subject.node .template #[.literal (.templateQuasi "needle")]
  check (((matchTree (.containsString "needle") template .alpha {}).toOption.bind id).isSome)
    "string predicate missed a template quasi"
  check ((matchTree (.stringRegex regex) (.literal (.templateQuasi "name-42")) .alpha {}).toOption == some none)
    "regex literal predicate incorrectly matched a template quasi"
  let refPattern : ResolvedPattern := .identifier .reference "shared"
  let window ← IO.ofExcept (matchWindow #[refPattern, refPattern]
    #[.identifier .reference "x", .identifier .reference "x"] .alpha { free := ["shared"] })
  check (window.isSome) "matching window lost its identifier state"
  let mismatched ← IO.ofExcept (matchWindow #[refPattern, refPattern]
    #[.identifier .reference "x", .identifier .reference "y"] .alpha { free := ["shared"] })
  check (mismatched.isNone) "matching window did not preserve shared identifier correspondence"
  let declarator (binding : String) (initializer : ResolvedPattern) : ResolvedPattern :=
    .node .declarator #[
      .item (.identifier .binding binding),
      .item (.node (.option .init true) #[.item initializer])]
  let declaration (binding : String) (initializer : ResolvedPattern) : ResolvedPattern :=
    .node (.variable .let_) #[.item (.node (.list .declarations) #[.item (declarator binding initializer)])]
  let shadowPattern : ResolvedPattern := .node .block #[.item (.node (.list .body) #[
    .item (declaration "shadow" (.literal (.number "1"))),
    .item (declaration "other" (.identifier .reference "shadow"))])]
  let shadowSubject : Subject := .node .block #[.node (.list .body) #[
    .node (.variable .let_) #[.node (.list .declarations) #[
      .node .declarator #[.identifier .binding "inner", .node (.option .init true) #[.literal (.number "1")]]]],
    .node (.variable .let_) #[.node (.list .declarations) #[
      .node .declarator #[.identifier .binding "otherSource", .node (.option .init true) #[.identifier .reference "inner"]]]]]]
  let shadowState ← match prebind { free := ["shadow"] } "shadow" "outer" with
    | some state => pure state
    | none => throw (IO.userError "could not prebind outer shadow")
  check ((firstBindingMismatch shadowPattern shadowSubject shadowState).toOption == some none)
    "sequential block binding was confused with its shadowed outer binding"
  check ((firstBindingMismatchWithBudget shadowPattern shadowSubject shadowState 1).toOption == some none)
    "diagnostic traversal exceeded its supplied work budget"
  -- Binding visits even a floating guard after a potentially mismatching item.
  let pending : PendingPattern := .node (.list .arguments) #[
    .item (.literal (.number "1")), .floating (.containsBinding .expression "Late")]
  let .error reason := bindPartAnchors #[.gap, .item pending] [] |
    throw (IO.userError "window binding skipped an unresolved nested guard")
  check (reason.contains "Late") "missing anchor name in binding error"
  let .ok #[.gap, .item (.node (.list .arguments) #[.item _, .floating (.containsBinding _ anchor)])] :=
      bindPartAnchors #[.gap, .item pending] [("Late", "actual")] |
    throw (IO.userError "binding changed a window gap or floating guard")
  check (anchor.binding == "actual") "floating guard lost its binding"

end
