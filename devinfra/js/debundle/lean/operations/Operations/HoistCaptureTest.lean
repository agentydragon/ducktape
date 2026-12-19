module

import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Hoists see a/read, an intervening non-function in b, then b/read.
The two read functions capture different cells with the same local name.
Both declarations of a/x resolve to its first cell. -/
private def program (redirect : Bool) : Except String Program :=
  AlignedScalarFixture.decode [
    ("main.mjs", [7], "import {read as a} from './a.mjs'; import {read as b} from './b.mjs';" ++
      "export const result = 10 * a() + " ++ (if redirect then "a()" else "b()") ++ ";"),
    ("a.mjs", [0,2,3], "var x = 2; var x = 3; export function read() { return x; }"),
    ("b.mjs", [1,4,5], "var x = 7; const pad = 0; export function read() { return x; }")]

private def realHoists : IO Unit := do
  for redirect in [false,true] do
    let p ← IO.ofExcept (program redirect)
    let l ← IO.ofExcept (checkLink p)
    let .ok () s := Machine.runUnits 128 (unitsOf l.linked) l.ready |
      throw (IO.userError "captured function call failed")
    let exports ← IO.ofExcept (EntryExports.resolve p.entry l.linked)
    let some cell := exports.lookup "result" | throw (IO.userError "missing result")
    let .ok v _ := readCell cell s | throw (IO.userError "uninitialized result")
    unless v == (if redirect then .num 33 else .num 37) do
      throw (IO.userError "wrong captured binding after owner change")
  let p ← IO.ofExcept (program false)
  let bad := { p with modules := p.modules.map fun m =>
    if m.name == "b.mjs" then { m with body := (3,.expr .undef) :: m.body } else m }
  let .error reason := checkLink bad | throw (IO.userError "accepted duplicate occurrence")
  unless reason == "model: two statements have one identity" do
    throw (IO.userError ("unexpected duplicate refusal: " ++ reason))

/-- An empty provider between hoists does not install a function. The next
provider swaps the order of the two x bindings. Check actual capture slots,
including an alias of the first x and a name with no binding. -/
private def opaqueHoists : IO Unit := do
  let a : Addr := ⟨1, 0⟩
  let b : Addr := ⟨3, 0⟩
  let env := fun x y => ({vars := [("f", x), ("x", x), ("x", y), ("alias", x)], this := .undef} : Env)
  let provider := fun id => Stmt.opaque id [] [("f", 0, .ordinary false)] ["x", "alias", "absent"] .world
  let rows : List LinkedUnit := [(0, provider 0, env a b),
    (1, .opaque 1 [] [] [] .world, env a b), (2, provider 2, env b a)]
  let start : State World.probe := {initialState World.probe 3 [] with
    cells := #[#[], #[⟨some .undef, true⟩], #[], #[⟨some .undef, true⟩]]}
  let .ok () s := initFunctionsIndexed rows start | throw (IO.userError "opaque hoist failed")
  for (id, dest) in [(0, a), (2, b)] do
    let .ok (.obj addr) _ := readCell dest s | throw (IO.userError "missing opaque function")
    let some (.opaque code 1 cells false) := (s.objAt addr).bind Obj.code |
      throw (IO.userError "wrong opaque function")
    unless code == id && cells == [some dest, some dest, some dest, none] do
      throw (IO.userError "wrong opaque capture after scope change")

public def main : IO Unit := do
  realHoists
  opaqueHoists
