module

public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

/-! Positions in a linked schedule. Planning inspects only unit identities.
The checker that consumes a script still proves each exchange and compares
the final schedule, including captured bindings, with its requested target. -/

namespace CoreJS.ExchangeScript

/-- Each nonempty insertion stores its lowest index and the distance to
its highest. Supplied indices can be replayed directly, in any order. -/
inductive Plan where
  | ofList (indices : List Nat)
  | run (start extra : Nat) (tail : Plan)

namespace Plan

def prepend (start : Nat) : Nat → Plan → Plan
  | 0, tail => tail
  | extra + 1, tail => .run start extra tail

/-- Expose just the next exchange, sharing the remaining insertions. -/
def uncons : Plan → Option (Nat × Plan)
  | .ofList [] => none
  | .ofList (i :: is) => some (i, .ofList is)
  | .run start extra tail => some (start + extra, prepend start extra tail)

def take : Nat → Plan → List Nat
  | 0, _ => []
  | n + 1, p => match p.uncons with
    | none => []
    | some (i, rest) => i :: rest.take n

def drop : Nat → Plan → Plan
  | 0, p => p
  | n + 1, p => match p.uncons with
    | none => p
    | some (_, rest) => rest.drop n

/-- Count exchanges without visiting individual generated positions. -/
def length : Plan → Nat
  | .ofList indices => indices.length
  | .run _ extra tail => extra + 1 + tail.length

def toList : Plan → List Nat
  | .ofList indices => indices
  | .run start extra tail => ((List.range (extra + 1)).reverse.map (start + ·)) ++ tail.toList

end Plan

/-- Validate all ID occurrences before replay. The first remaining match
gives the width of one descending run, with no run for an unmoved unit. -/
def insertions (remaining : List Nat) (start : Nat) : List Nat → Option Plan
  | [] => if remaining.isEmpty then some (.ofList []) else none
  | id :: ids => do
    let width ← remaining.findIdx? (· == id)
    let more ← insertions (remaining.erase id) (start + 1) ids
    return Plan.prepend start width more

def exchanges (remaining : List Nat) (start : Nat) (ids : List Nat) : Option (List Nat) :=
  (insertions remaining start ids).map Plan.toList

/-- Each consumer proves its own swaps and checks the resulting target. -/
def planFor (before after : List LinkedUnit) : Option Plan :=
  insertions (before.map (·.id)) 0 (after.map (·.id))

def scriptFor (before after : List LinkedUnit) : Option (List Nat) :=
  exchanges (before.map (·.id)) 0 (after.map (·.id))

/-- Enumerate the pairs in a proposed suffix, assuming every listed swap.
Only IDs and positions are inspected. No checker runs on these pairs. -/
def requestedPairs (units : List Nat) (indices : List Nat) : Option (Array (Nat × Nat)) := do
  let mut current := units.toArray
  let mut pairs := #[]
  for i in indices do
    let a ← current[i]?
    let b ← current[i+1]?
    pairs := pairs.push (a, b)
    current := (current.set! i b).set! (i+1) a
  return pairs

end CoreJS.ExchangeScript

end
