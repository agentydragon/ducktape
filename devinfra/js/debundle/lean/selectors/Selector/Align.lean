module

public import Std

@[expose] public section

/-!
# Align ordered selector lists with run holes

A fixed run is contiguous and ordered; a gap absorbs any number of items.
Matching is greedy-leftmost with rollback when a later fixed run fails. The
caller supplies immutable match state, so a failed branch cannot leak a name
binding into the next branch.
-/

namespace Selector.Align

inductive Part (α : Type) where
  | item (value : α)
  | gap
  /-- A floating item has an implicit gap on either side. -/
  | floating (value : α)
  deriving Repr, BEq, Inhabited

structure Match (σ : Type) where
  state : σ
  /-- One subject position per input part; gaps have none. -/
  positions : Array (Option Nat)
  deriving Repr, Inhabited

/-- Propagate an unsupported construct or exhausted matching
budget from an item comparison. A failure must not become a normal non-match. -/
partial def searchM (matchItem : α → β → σ → Except ε (Option σ))
    (pattern : Array (Part α)) (subject : Array β) (p s : Nat)
    (state : σ) (positions : Array (Option Nat)) : Except ε (Option (Match σ)) := do
  if p == pattern.size then
    return if s == subject.size then some ⟨state, positions⟩ else none
  match pattern[p]? with
  | none => return none
  | some .gap =>
    for candidate in [s:subject.size + 1] do
      if let some result ← searchM matchItem pattern subject (p + 1) candidate state (positions.push none) then
        return some result
    return none
  | some (.item value) =>
    let some target := subject[s]? | return none
    let some next ← matchItem value target state | return none
    searchM matchItem pattern subject (p + 1) (s + 1) next (positions.push (some s))
  | some (.floating value) =>
    for candidate in [s:subject.size] do
      if let some target := subject[candidate]? then
        if let some next ← matchItem value target state then
          for nextPos in [candidate + 1:subject.size + 1] do
            if let some result ← searchM matchItem pattern subject (p + 1) nextPos next
                (positions.push (some candidate)) then
              return some result
    return none

def alignM (matchItem : α → β → σ → Except ε (Option σ))
    (pattern : Array (Part α)) (subject : Array β) (initial : σ) : Except ε (Option (Match σ)) :=
  searchM matchItem pattern subject 0 0 initial #[]

/-- Return the first complete alignment and its final state. -/
def align (matchItem : α → β → σ → Option σ)
    (pattern : Array (Part α)) (subject : Array β) (initial : σ) : Option (Match σ) :=
  let result : Except Empty (Option (Match σ)) :=
    alignM (fun a b state => .ok (matchItem a b state)) pattern subject initial
  match result with
  | .ok value => value
  | .error impossible => nomatch impossible

end Selector.Align

namespace Selector.Align

/-- Enumerate every complete top-level alignment, retaining the independent
state of each successful branch. Unlike `alignM`, this is for selector sites:
distinct placements must remain visible to ambiguity detection. -/
def lowerBound (positions : Array Nat) (target : Nat) : Nat := Id.run do
  let mut low := 0
  let mut high := positions.size
  while low < high do
    let middle := low + (high - low) / 2
    if positions[middle]! < target then low := middle + 1
    else high := middle
  return low

def positionsInRange (positions : Array Nat) (start stop : Nat) : Array Nat :=
  positions.extract (lowerBound positions start) (lowerBound positions stop)

partial def searchAllM (possiblePositions : Option (Array (Array Nat)))
    (matchItem : α → β → σ → Except ε (Option σ))
    (exhausted : ε) (pattern : Array (Part α)) (subject : Array β) (p s : Nat)
    (state : σ) (positions : Array (Option Nat)) : StateT Nat (Except ε) (Array (Match σ)) := do
  let remaining ← get
  if remaining == 0 then throw exhausted
  set (remaining - 1)
  if p == pattern.size then
    return if s == subject.size then #[⟨state, positions⟩] else #[]
  match pattern[p]? with
  | none => return #[]
  | some .gap =>
    -- A final gap must absorb the rest; trying every shorter suffix cannot
    -- complete an anchored alignment and makes broad selectors quadratic.
    if p + 1 == pattern.size then
      return #[⟨state, positions.push none⟩]
    let mut found := #[]
    -- A gap before a fixed item need only try positions whose indexed root
    -- features can match that item. The supplied positions are a sorted
    -- superset; `matchItem` remains authoritative for the full tree.
    if let some (.item _) := pattern[p + 1]? then
      if let some index := possiblePositions then
        let candidates := positionsInRange (index[p + 1]?.getD #[]) s subject.size
        for candidate in candidates do
          found := found ++ (← searchAllM possiblePositions matchItem exhausted pattern subject
            (p + 1) candidate state (positions.push none))
      else
        for candidate in [s:subject.size + 1] do
          found := found ++ (← searchAllM possiblePositions matchItem exhausted pattern subject
            (p + 1) candidate state (positions.push none))
    else
      for candidate in [s:subject.size + 1] do
        found := found ++ (← searchAllM possiblePositions matchItem exhausted pattern subject
          (p + 1) candidate state (positions.push none))
    return found
  | some (.item value) =>
    let some target := subject[s]? | return #[]
    let some next ← liftM (matchItem value target state) | return #[]
    searchAllM possiblePositions matchItem exhausted pattern subject (p + 1) (s + 1) next (positions.push (some s))
  | some (.floating value) =>
    let mut found := #[]
    let candidates := match possiblePositions with
      | some index => positionsInRange (index[p]?.getD #[]) s subject.size
      | none => Array.range (subject.size - s) |>.map (· + s)
    for candidate in candidates do
      if let some target := subject[candidate]? then
        if let some next ← liftM (matchItem value target state) then
          for nextPos in [candidate + 1:subject.size + 1] do
            found := found ++ (← searchAllM possiblePositions matchItem exhausted pattern subject (p + 1) nextPos next
              (positions.push (some candidate)))
    return found

def alignAllM (matchItem : α → β → σ → Except ε (Option σ))
    (pattern : Array (Part α)) (subject : Array β) (initial : σ)
    (budget : Nat) (exhausted : ε) : Except ε (Array (Match σ)) := do
  let (result, _) ← (searchAllM none matchItem exhausted pattern subject 0 0 initial #[]).run budget
  return result

/-- Enumerate every complete top-level alignment using a conservative site index.
`possiblePositions[i]` must be a sorted, duplicate-free superset of every subject
position that can match or produce an explicit error for item part `i`; gaps use
an empty array. The full matcher still decides every visited site, preserving
match states and failures while avoiding calls for root-incompatible subjects. -/
def alignAllIndexedM (possiblePositions : Array (Array Nat))
    (matchItem : α → β → σ → Except ε (Option σ))
    (pattern : Array (Part α)) (subject : Array β) (initial : σ)
    (budget : Nat) (exhausted : ε) : Except ε (Array (Match σ)) := do
  let (result, _) ← (searchAllM (some possiblePositions) matchItem exhausted
    pattern subject 0 0 initial #[]).run budget
  return result

end Selector.Align

end
