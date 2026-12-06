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

private partial def search (matchItem : α → β → σ → Option σ)
    (pattern : Array (Part α)) (subject : Array β) (p s : Nat)
    (state : σ) (positions : Array (Option Nat)) : Option (Match σ) := do
  if p == pattern.size then
    if s == subject.size then some ⟨state, positions⟩ else none
  else
    match pattern[p]? with
    | none => none
    | some .gap =>
      for candidate in [s:subject.size + 1] do
        if let some result := search matchItem pattern subject (p + 1) candidate state (positions.push none) then
          return result
      none
    | some (.item value) => do
      let target ← subject[s]?
      let state ← matchItem value target state
      search matchItem pattern subject (p + 1) (s + 1) state (positions.push (some s))
    | some (.floating value) =>
      for candidate in [s:subject.size] do
        if let some target := subject[candidate]? then
          if let some next := matchItem value target state then
            -- A floating item supplies a gap on both sides.
            for nextPos in [candidate + 1:subject.size + 1] do
              if let some result := search matchItem pattern subject (p + 1) nextPos next
                  (positions.push (some candidate)) then
                return result
      none

/-- Return the first complete alignment and its final state. -/
def align (matchItem : α → β → σ → Option σ)
    (pattern : Array (Part α)) (subject : Array β) (initial : σ) : Option (Match σ) :=
  search matchItem pattern subject 0 0 initial #[]

end Selector.Align
