import Std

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
private partial def searchM (matchItem : α → β → σ → Except ε (Option σ))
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
