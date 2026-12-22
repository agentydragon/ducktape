module

public import EsmSplit.CoreJS.JSString
import EsmSplit.CoreJS.Number

/-! A fragment of flagless, anchored RegExp. Compile to ordered alternatives
over UTF-16 suffixes. Capture slots are local to each subexpression: branches
pad skipped groups with undefined, and repetitions retain only the last
iteration. Unsupported syntax fails compilation, separately from no match. -/

namespace CoreJS.Anchored

private abbrev Units := List UInt16
private abbrev Captures := List (Option JSString)

private structure Matcher where
  slots : Nat
  run : Units → List (Units × Captures)

private def empty : Matcher := ⟨0, fun s => [(s, [])]⟩

private def one (test : UInt16 → Bool) : Matcher :=
  ⟨0, fun s => match s with
    | u :: rest => if test u then [(rest, [])] else []
    | [] => []⟩

private def thenMatch (a b : Matcher) : Matcher :=
  ⟨a.slots + b.slots, fun s =>
    (a.run s).flatMap fun (rest, xs) => (b.run rest).map fun (tail, ys) => (tail, xs ++ ys)⟩

private def either (a b : Matcher) : Matcher :=
  ⟨a.slots + b.slots, fun s =>
    ((a.run s).map fun (rest, xs) => (rest, xs ++ List.replicate b.slots none)) ++
    ((b.run s).map fun (rest, ys) => (rest, List.replicate a.slots none ++ ys))⟩

private def capture (a : Matcher) : Matcher :=
  ⟨a.slots + 1, fun s => (a.run s).map fun (rest, xs) =>
    (rest, some (JSString.ofUnits (s.take (s.length - rest.length))) :: xs)⟩

-- Every optional iteration must consume at least one unit (RepeatMatcher).
-- Required iterations may match empty. Try continuing before stopping.
private def greedy (a : Matcher) (min : Nat) (s : Units) (prev : Captures) :
    Nat → List (Units × Captures)
  | 0 => if min == 0 then [(s, prev)] else []
  | n + 1 =>
    ((a.run s).flatMap fun (rest, xs) =>
      if min == 0 && rest.length == s.length then []
      else greedy a (min - 1) rest xs n) ++
    (if min == 0 then [(s, prev)] else [])

private def repeatMatch (a : Matcher) (min : Nat) (max : Option Nat) : Matcher :=
  ⟨a.slots, fun s => greedy a min s (List.replicate a.slots none) (max.getD (s.length + min))⟩

private def quantify (a : Matcher) (cs : List Char) : Option (Matcher × List Char) := do
  match cs with
  | '?' :: tail => return (repeatMatch a 0 (some 1), tail)
  | '*' :: tail => return (repeatMatch a 0 none, tail)
  | '+' :: tail => return (repeatMatch a 1 none, tail)
  | '{' :: tail =>
    let lo := tail.takeWhile Char.isDigit
    let ',' :: rest := tail.drop lo.length | none
    let hi := rest.takeWhile Char.isDigit
    let '}' :: rest := rest.drop hi.length | none
    let min ← (String.ofList lo).toNat?
    let max ← (String.ofList hi).toNat?
    guard (min ≤ max)
    return (repeatMatch a min (some max), rest)
  | _ => return (a, cs)

private def ranges : List Char → Option (List (Nat × Nat))
  | [] => some []
  | a :: '-' :: b :: tail => do
    guard (a.isAlphanum && b.isAlphanum && a ≤ b)
    return (a.toNat, b.toNat) :: (← ranges tail)
  | c :: tail => do
    guard (c.isAlphanum || (c == '-' && tail.isEmpty))
    return (c.toNat, c.toNat) :: (← ranges tail)

/-- Plain alphanumerics and ordered ranges in a non-Unicode character class. -/
public def classTest (body : List Char) : Option (UInt16 → Bool) := do
  let rs ← ranges body
  return fun u => rs.any fun (lo, hi) => lo ≤ u.toNat && u.toNat ≤ hi

private def atom : List Char → Option (Matcher × List Char)
  | '[' :: tail => do
    let body := tail.takeWhile (· != ']')
    let ']' :: rest := tail.drop body.length | none
    return (one (← classTest body), rest)
  | '\\' :: 'd' :: tail =>
    some (one (fun u => 48 ≤ u.toNat && u.toNat ≤ 57), tail)
  | '\\' :: 's' :: tail =>
    some (one (fun u => Num.isSpace (Char.ofNat u.toNat)), tail)
  | '\\' :: c :: tail => do
    guard (".+*?()[]{}|^$\\/".contains c)
    return (one (fun u => u.toNat == c.toNat), tail)
  | c :: tail => do
    guard (c.isAlphanum || "=<>:-_ ".contains c)
    return (one (fun u => u.toNat == c.toNat), tail)
  | [] => none

-- Every top-level alternative must start with ^ and finish with $. Within
-- groups only ordinary and non-capturing disjunctions are supported.
private partial def parse (top : Bool) (cs : List Char) (acc : Matcher) :
    Option (Matcher × List Char) := do
  match cs with
  | ['$'] => guard top; return (acc, [])
  | '$' :: '|' :: '^' :: tail =>
    guard top
    let (other, rest) ← parse true tail empty
    return (either acc other, rest)
  | ')' :: tail => guard (!top); return (acc, tail)
  | '|' :: tail =>
    guard (!top)
    let (other, rest) ← parse false tail empty
    return (either acc other, rest)
  | _ =>
    let (a, rest) ← match cs with
      | '(' :: '?' :: ':' :: tail => parse false tail empty
      | '(' :: tail => do
        let (inner, rest) ← parse false tail empty
        pure (capture inner, rest)
      | _ => atom cs
    let (a, rest) ← quantify a rest
    parse top rest (thenMatch acc a)

public def run (source : String) (input : JSString) : Option (Option (List (Option JSString))) := do
  guard (source.toList.all fun c => c.toNat < 128)
  let '^' :: tail := source.toList | none
  let (matcher, []) ← parse true tail empty | none
  let some (_, slots) := (matcher.run input.units).find? (·.1.isEmpty) | return none
  return some (some input :: slots)

end CoreJS.Anchored
