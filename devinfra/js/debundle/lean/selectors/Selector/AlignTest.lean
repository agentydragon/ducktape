module

import Selector.Align

public section

open Selector.Align

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

/-- A fresh variable records one subject; another occurrence must agree. -/
private def bind (name : String) (value : Nat) (state : List (String × Nat)) : Option (List (String × Nat)) :=
  match state.lookup name with
  | some old => if old == value then some state else none
  | none => some ((name, value) :: state)

def main : IO Unit := do
  let some result := align bind #[.gap, .item "x", .gap, .item "x"] #[1, 2, 2] [] |
    throw (IO.userError "failed backtracking alignment")
  check (result.positions == #[none, some 1, none, some 2]) "wrong backtracking alignment"
  check (result.state.lookup "x" == some 2) "failed branch leaked its binding"
  check ((align bind #[.item "x"] #[1, 2] []).isNone) "unholed list was not anchored"
  check ((align bind #[.item "x", .gap] #[1, 2] []).isSome) "trailing gap failed"
  check ((align bind #[.gap, .item "x"] #[1, 2] []).isSome) "leading gap failed"
  check ((align bind #[.floating "x"] #[1, 2, 3] []).isSome) "floating item failed"
  let some empty := align bind #[.gap] #[] [] | throw (IO.userError "empty gap failed")
  check (empty.positions == #[none]) "empty gap alignment incorrect"
  let bad : String → Nat → Unit → Except String (Option Unit) := fun _ value _ =>
    if value == 2 then .error "unsupported" else .ok none
  match alignM bad #[.gap, .item "x"] #[1, 2] () with
  | .error "unsupported" => pure ()
  | _ => throw (IO.userError "matching failure was treated as a normal non-match")
  let enumerate : String → Nat → List (String × Nat) → Except String (Option (List (String × Nat))) :=
    fun a b state => .ok (bind a b state)
  let all ← IO.ofExcept (alignAllM enumerate #[.gap, .item "x", .gap] #[1, 2, 1] [] 100 "budget exhausted")
  check (all.map (·.positions) == #[#[none, some 0, none], #[none, some 1, none], #[none, some 2, none]])
    "top-level alignment did not enumerate all distinct sites"
  let indexed ← IO.ofExcept (alignAllIndexedM #[#[], #[0, 1, 2], #[]] enumerate
    #[.gap, .item "x", .gap] #[1, 2, 1] [] 100 "budget exhausted")
  check (indexed.map (·.positions) == all.map (·.positions))
    "indexed top-level enumeration differs from exhaustive enumeration"
  let repeated ← IO.ofExcept (alignAllM enumerate #[.item "x", .gap, .item "x"] #[1, 2, 1] [] 100 "budget exhausted")
  check (repeated.size == 1 && repeated[0]!.state.lookup "x" == some 1)
    "alignment branches did not preserve independent identifier mappings"
  match alignAllM enumerate #[.gap, .item "x", .gap] #[1, 2, 1] [] 1 "budget exhausted" with
  | .error "budget exhausted" => pure ()
  | _ => throw (IO.userError "exhausted alignment work budget was ignored")
  let broad ← IO.ofExcept (alignAllM enumerate #[.gap, .item "x", .gap]
    (Array.range 1000) [] 2500 "budget exhausted")
  check (broad.size == 1000) "trailing gap did not enumerate a broad selector in linear work"

end
