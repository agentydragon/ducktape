module

import Checker.Machine.Footprint.Idle

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def func (kind : FuncKind) (body : List Stmt) : Func := .mk (.fixed "") kind false [] body none
private def arrow (body : List Stmt) : Expr := .func (func .arrow body)
private def const (x : Name) (e : Expr) : Stmt := .decl .const x e
private def reset (x : Name) (e : Expr := .undef) : Stmt := .decl .var x e
private def set (x : Name) (e : Expr) : Stmt := .expr (.assign (.var x) e)
private def call (f : Name) : Expr := .call (.var f) []
private def host (args : List Expr := []) : Expr := .call (.prim (.globalRef "external") []) args

/-- The state before the last two statements, and those two. -/
private def last (body : List Stmt) : IO ((ready : State World.probe) × (pre : List LinkedUnit) × LinkedUnit × LinkedUnit) := do
  let p := Program.single body
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  let peer :: row :: pre := (unitsOf linked).reverse | throw (IO.userError "expected two statements")
  return ⟨ready, pre.reverse, row, peer⟩

public def main : IO Unit := do
  let mismatches ← IO.mkRef (#[] : Array String)
  let check (name : String) (expected : Bool) (pre : List Stmt) (row peer : Stmt) := do
    let ⟨ready, pre, row, peer⟩ ← last (pre ++ [row, peer])
    let k := (Footprint.Known.start [] ready).extend pre
    unless (k.idle? row peer).isSome == expected do
      mismatches.modify (·.push s!"{name}: expected {if expected then "an exchange" else "a refusal"}")
  let start := const "start" (host)
  let flag := reset "flag"
  let ask := const "result" (host)
  check "private reset" true [] flag ask
  check "private reset after a host call" true [start] flag ask
  -- An assignment takes more steps than the peer needs to reach the host, which may throw.
  -- After a statement that takes longer still, no such budget reaches the pair.
  let long := const "long" (.obj [.init (.str "u") (.num 1), .init (.str "v") (.num 2), .init (.str "w") (.num 3)])
  check "host throw within the budget of an assignment" false [flag] (set "flag" .undef) ask
  check "assignment" true [long, flag] (set "flag" .undef) ask
  check "assignment of another value" true [long, reset "flag" (.num 3)] (set "flag" (.num 3)) ask
  check "the row changes the binding" false [long, reset "flag" (.num 3)] (set "flag" (.num 4)) ask

  -- The row restores what the peer overwrites, so only its position before the peer is idle.
  let source := reset "source" (.num 1)
  let copy := reset "copy" (.num 1)
  let copies := set "copy" (.var "source")
  check "peer writes another binding" true [long, source, copy, reset "other"] copies (set "other" (.num 2))
  check "peer writes another value" false [long, source, copy] copies (set "copy" (.num 2))

  -- The peer runs from the same state in both orders. A value that it restores itself is
  -- therefore unobservable, but an opaque peer proves nothing about the value it leaves.
  let flips (inside : List Stmt) := const "flip" (arrow ([set "flag" (.num 1)] ++ inside ++ [set "flag" .undef, .ret (.num 7)]))
  check "peer restores the value" true [flips []] flag (const "result" (call "flip"))
  check "peer restores the value after a host call" false [flips [.expr (host)]] flag (const "result" (call "flip"))

  -- The throw needs fewer steps than the row. Exhausting the row first hides it.
  let fails := Stmt.throw (.num 5)
  let clear := set "flag" .undef
  check "early throw" false [flag] clear fails
  check "throw that takes as long as the row" true [] flag fails
  check "early throw behind a longer statement" true [long, flag] clear fails
  let ⟨ready, pre, row, peer⟩ ← last [flag, clear, fails]
  let .ok () start := Machine.runUnits 100 pre ready | throw (IO.userError "the prefix failed")
  let ends (us : List LinkedUnit) (fuel : Nat) := match Machine.runUnits fuel us start with
    | .fuel => "fuel" | .throw .. => "throw" | _ => "other"
  unless (List.range 8).any fun fuel => ends [row, peer] fuel == "fuel" && ends [peer, row] fuel == "throw" do
    throw (IO.userError "expected a budget that tells the refused orders apart")

  -- Code that the row runs is judged by what it reads. A read through a getter has no summary.
  let pick := const "pick" (arrow [.ret (.var "source")])
  let picked := reset "picked" (.num 1)
  let picks := set "picked" (call "pick")
  check "function over a private binding" true [long, source, pick, picked] picks ask
  check "function over a binding that the peer can write" false
    [long, source, pick, picked] picks (const "result" (host [arrow [set "source" (.num 2)]]))
  check "getter" false [long, source, const "box" (.obj [.getter (.str "v") (func .method [.ret (.var "source")])]), picked]
    (set "picked" (.get (.var "box") (.str "v"))) ask

  -- A captured binding can change during the peer, or during any later call.
  let writer := host [arrow [set "flag" (.num 1)]]
  check "peer captures the binding" false [] flag (const "result" writer)
  check "earlier callback writes the binding" false [const "start" writer] flag ask
  check "earlier callback writes another binding" true
    [reset "other", const "start" (host [arrow [set "other" (.num 1)]])] flag ask
  let found ← mismatches.get
  unless found.isEmpty do throw (IO.userError ("\n".intercalate found.toList))
