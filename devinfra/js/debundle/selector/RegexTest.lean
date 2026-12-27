module

import Selector.Regex

public section

open Debundle.SelectorRegex

private def expectMatch (pattern value : String) (expected : Bool) : IO Unit := do
  match matchesPattern pattern value with
  | .ok actual =>
      if actual != expected then
        throw <| IO.userError s!"regex {pattern} on {value} returned {actual}, expected {expected}"
  | .error error => throw <| IO.userError s!"regex {pattern} was unexpectedly rejected: {error}"

private def expectRejected (pattern : String) : IO Unit := do
  match compile pattern with
  | .ok _ => throw <| IO.userError s!"unsupported regex {pattern} was accepted"
  | .error _ => pure ()

private def expectExhausted (pattern value : String) (budget : Nat) : IO Unit := do
  let regex ← IO.ofExcept (compile pattern)
  match (search regex value.toList.toArray).run budget with
  | .error "regex match exceeded the matcher work budget" => pure ()
  | _ => throw (IO.userError s!"regex {pattern} did not report exhaustion")

def main : IO Unit := do
  -- The active CSS-module selectors use anchored names and ASCII ranges.
  expectMatch "^Component-item__[A-Za-z0-9_-]+$" "Component-item__a9-BC_" true
  expectMatch "^Component-item__[A-Za-z0-9_-]+$" "prefix Component-item__a9" false
  expectMatch "^Component-item__[A-Za-z0-9_-]+$" "Component-item__" false

  -- Unanchored search is the selector contract; anchors still pin string boundaries.
  expectMatch "module" "prefix-module-suffix" true
  expectMatch "^module" "prefix-module-suffix" false
  expectMatch "module$" "prefix-module-suffix" false
  expectMatch "module$" "prefix-module" true
  expectMatch "^$" "" true
  expectMatch "^$" "x" false

  -- Dot, literal dot classes, escaped punctuation, and zero-or-more.
  expectMatch "^./widget-.*[.]js$" "./widget-main.js" true
  expectMatch "^./widget-.*[.]js$" "./widget-mainXjs" false
  expectMatch "^a.b$" "a\nb" false
  expectMatch "^/static/example\\.js$" "/static/example.js" true
  expectMatch "^/static/example\\.js$" "/static/exampleXjs" false
  expectMatch "^Component\\-item__[A-Za-z0-9_-]+$" "Component-item__generated-1" true

  -- The active prefix patterns use exact decimal repetitions and a grouped
  -- alternative that tests an escaped '?' or the end-of-string anchor.
  expectMatch "^release-\\d{4}-\\d{2}-\\d{2}," "release-2026-12-05,more" true
  expectMatch "^release-\\d{4}-\\d{2}-\\d{2}," "release-26-12-05,more" false
  expectMatch "^\\d+$" "١٢٣" true
  expectMatch "^[0-9]+$" "١٢٣" false
  expectMatch "^/api/resource(\\?|$)" "/api/resource?cursor=1" true
  expectMatch "^/api/resource(\\?|$)" "/api/resource" true
  expectMatch "^/api/resource(\\?|$)" "prefix /api/resource?" false

  -- Optional repetitions and negated classes are part of the deliberate subset.
  expectMatch "^colou?r$" "color" true
  expectMatch "^colou?r$" "colour" true
  expectMatch "^[^0-9]+$" "letters-Only" true
  expectMatch "^[^0-9]+$" "letters-2" false

  -- Each path alone fits. The whole search must pay for the other branches,
  -- positions, iterations, and unsuccessful starts before a later success.
  expectExhausted "z|y|x|a" "a" 6
  expectExhausted "(a|aa)(a|aa)$" "aaa" 16
  expectExhausted "(ab){4}" "abababab" 12
  expectExhausted "a+$" "aaaaaaaaaaaa" 12
  expectExhausted "z" "aaaaaz" 8
  expectMatch "(a|aa)(a|aa)$" "aaa" true
  expectMatch "z" "aaaaaz" true
  expectMatch "^(a?)+$" "" true
  expectMatch "^a+$" "" false
  expectMatch "^(a|aa)*b$" "aaaaab" true
  expectMatch "^((a?)*b?)+$" "aaaabbba" true
  expectMatch "^a{0}$" "" true
  expectMatch "^a{1024}$" (String.ofList (List.replicate 1024 'a')) true
  expectMatch "^a{1024}$" "a" false

  -- Fail closed on malformed syntax and common unsupported Rust-regex forms.
  expectRejected "["
  expectRejected "[z-a]"
  expectRejected "(group"
  expectRejected "(?=lookahead)"
  expectRejected "\\w+"
  expectRejected "a{2,4}"
  expectRejected "a{1025}"
  expectRejected "[a&&b]"
  expectRejected "a*?"
  expectRejected "a\\"

end
