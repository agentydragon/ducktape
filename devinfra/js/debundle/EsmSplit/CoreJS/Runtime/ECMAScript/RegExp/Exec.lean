module

public import EsmSplit.CoreJS.JSString
import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Anchored

public section

namespace CoreJS.RegExpExec

structure Hit where
  index : Nat
  full : JSString
  captures : List (Option JSString)

def Hit.endIndex (hit : Hit) : Nat := hit.index + hit.full.units.length

/-- One UTF-16 unit or a greedy nonempty run, optionally captured as a
whole and optionally required to reach the end of the input. -/
private structure Run where
  accepts : UInt16 → Bool
  many : Bool
  capture : Bool
  atEnd : Bool

private def parseAtom (s : String) : Option (UInt16 → Bool) := do
  if let [c] := s.toList then
    guard (c.isAlphanum || "_:-,; ".contains c)
    return fun u => u.toNat == c.toNat
  let inner ← s.dropPrefix? "["
  let inner ← inner.toString.dropSuffix? "]"
  let negated := inner.startsWith "^"
  let body := if negated then inner.drop 1 else inner
  let test ← match body.toString.toList with
    | [c] => do
      guard (c.isAlphanum || "._:-,; ".contains c)
      pure (fun u : UInt16 => u.toNat == c.toNat)
    | cs => Anchored.classTest cs
  return fun u => test u != negated

private def parse (source : String) : Option Run := do
  guard (source.toList.all (·.toNat < 128))
  let atEnd := source.endsWith "$"
  let body := if atEnd then (source.dropEnd 1).toString else source
  let capture := body.startsWith "(" && body.endsWith ")"
  let body := if capture then ((body.drop 1).dropEnd 1).toString else body
  let many := body.endsWith "+"
  let atom := if many then (body.dropEnd 1).toString else body
  return ⟨← parseAtom atom, many, capture, atEnd⟩

/-- On an end assertion the leftmost possible hit is the maximal matching
suffix. Otherwise skip nonmembers and take the first run. Both scans are
linear, including when no suffix matches. Sticky searches cannot skip. -/
private def locate (pattern : Run) (input : JSString) (start : Nat) : Nat × List UInt16 :=
  let available := input.units.drop start
  let consume := fun units : List UInt16 =>
    if pattern.many then units.takeWhile pattern.accepts else (units.take 1).takeWhile pattern.accepts
  if pattern.atEnd then
    let suffix := (consume available.reverse).reverse
    (available.length - suffix.length, suffix)
  else
    let rest := available.dropWhile (fun u => !pattern.accepts u)
    (available.length - rest.length, consume rest)

private def scan (pattern : Run) (input : JSString) (start : Nat) (sticky : Bool) : Option Hit :=
  let (skipped, units) := locate pattern input start
  if units.isEmpty || (sticky && skipped != 0) then none
  else
    let full := JSString.ofUnits units
    some ⟨start + skipped, full, if pattern.capture then [some full] else []⟩

/-- An outer failure means unsupported syntax. A supported miss is distinct
from that failure even on empty input or with lastIndex past the end. -/
def run (source : String) (input : JSString) (start : Nat) (sticky : Bool) : Option (Option Hit) := do
  if source.startsWith "^" then
    let result ← Anchored.run source input
    if start != 0 then return none
    match result with
    | none => return none
    | some (some full :: groups) => return some ⟨0, full, groups⟩
    | _ => none
  return scan (← parse source) input start sticky

/-- A successful search cannot precede the requested UTF-16 offset.
A sticky search cannot advance past a mismatching position. -/
theorem run_position {source input start sticky hit}
    (found : run source input start sticky = some (some hit)) :
    start ≤ hit.index ∧ (sticky = true → hit.index = start) := by
  unfold run at found
  split at found
  · cases h : Anchored.run source input with
    | none => simp [h] at found
    | some result =>
      by_cases zero : start = 0
      · simp [h, zero] at found
        split at found <;> simp_all <;> grind
      · simp [h, zero] at found
  · cases h : parse source with
    | none => simp [h] at found
    | some pattern =>
      cases eq : locate pattern input start with
      | mk skipped units =>
        simp [h, scan, eq] at found
        grind

end CoreJS.RegExpExec

end
