module

import Checker.Machine.Compose
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def arrow (body : List Stmt) (params : List Name := []) : Expr :=
  .func (.mk (.fixed "") .arrow false params body none)

private def getter (body : List Stmt) : Func := .mk (.fixed "k") .normal false [] body none
private def const (x : Name) (e : Expr) : Stmt := .decl .const x e
private def host (args : List Expr := []) : Expr := .call (.host "external") args
private def global (x : String) : Expr := .prim (.globalRef x) []
private def least : Expr := .get (global "Math") (.str "min")
private def field (x : Name) : Expr := .get (.var x) (.str "k")

private def linkUnits (body : List Stmt) : IO (State World.probe × List LinkedUnit) := do
  let p := Program.single body
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  return (ready, unitsOf linked)

/-- How many statements the summaries take from the start, and whether they
used a promise. Every statement goes through `Footprint.budget?` alone. -/
private def summarized (ps : List HostPromise) (s : State World.probe) : List LinkedUnit → IO (Nat × Bool)
  | [] => return (0, false)
  | u :: us => do
    let some ⟨used, b⟩ := Footprint.budget? ps s u | return (0, false)
    unless used do
      -- Without a promise the probe itself shows the boundary and the state.
      let .fuel := Machine.runUnits (b.threshold-1) [u] s | throw (IO.userError "finished below the threshold")
      let .ok () next := Machine.runUnits b.threshold [u] s | throw (IO.userError "stopped at the threshold")
      unless (StateMatch.probe next b.next).isSome do throw (IO.userError "wrong post-state")
    let (n, more) ← summarized ps b.next us
    return (n+1, used || more)

public def main : IO Unit := do
  let promises := [HostPromise.ecmascript]
  let accept (name : String) (body : List Stmt) (uses := false) (ps : List HostPromise := promises) := do
    let (ready, units) ← linkUnits body
    let got ← summarized ps ready units
    unless got == (units.length, uses) do throw (IO.userError s!"{name}: summarized {got} of {units.length}")
    let some ⟨used, _⟩ := Compose.prefix? ps ready units | throw (IO.userError s!"{name}: no prefix budget")
    unless used == uses do throw (IO.userError s!"{name}: wrong promise flag")
  /- No rule may complete the last statement. The ones before `free` do. -/
  let refuse (name : String) (body : List Stmt) (free := body.length-1) (ps : List HostPromise := promises) := do
    let (ready, units) ← linkUnits body
    if (Compose.prefix? ps ready (units.take free)).isNone then throw (IO.userError s!"{name}: refused its setup")
    if (Compose.prefix? ps ready (units.take (free+1))).isSome then throw (IO.userError s!"accepted {name}")
  let box := const "box" (.obj [.init (.str "k") (.num 1)])
  let counter := Stmt.decl .let_ "calls" (.num 0)
  let assign (n : Float) := Stmt.expr (.assign (.var "calls") (.num n))
  accept "declarations" [const "a" (.num 1), .decl .var "b" (.var "a"), .decl .let_ "c" (.binary .add (.var "a") (.num 2)),
    .funDecl (.mk (.fixed "f") .normal false [] [] none), const "g" (arrow [.ret (.var "c")])]
  accept "records and arrays" [box, const "seen" (field "box"), const "list" (.arr [.var "seen", .num 2]),
    .expr (.assign (.member (.var "box") (.str "k")) (.num 3)), const "word" (.regexp ⟨"k", ""⟩)]
  -- These need more steps than other statements get.
  accept "long literals" [const "ones" (.arr (List.replicate 20000 (.num 1))),
    const "pairs" (.arr (List.replicate 9000 (.arr [.unary .neg (.num 1), .num 2])))]
  let recursion := [const "f" (arrow [.ret (.call (.var "f") [])]), .expr (.call (.var "f") [])]
  -- Above the cap the evaluation must stop before it overflows the stack.
  for (name, body, large) in [("long", [const "ones" (.arr (List.replicate 20000 (.num 1)))], false),
      ("too long", [const "ones" (.arr (List.replicate 1000000 (.num 1)))], true),
      ("recursive", recursion, false)] do
    let (ready, units) ← linkUnits body
    let some u := units.getLast? | throw (IO.userError "no unit")
    unless Footprint.tooLarge ready u == large do throw (IO.userError s!"{name}: wrong size verdict")
    if large && (Footprint.budget? promises ready u).isSome then throw (IO.userError s!"{name}: ignored the cap")
  accept "local calls" [counter, const "bump" (arrow [assign 1, .ret (.num 7)]), const "a" (.call (.var "bump") [])]
  accept "caught throw" [.tryCatch (.block [.throw (.num 1)]) (some "e") (.block [.expr (.var "e")])]
  accept "promised read" [const "min" least, const "a" (.num 1)] (uses := true)
  accept "promised read in a local call" [const "f" (arrow [.ret least]), const "min" (.call (.var "f") [])] (uses := true)
  accept "constant that needs no promise" [const "pi" (.get (.host "%Math%") (.str "PI"))] (ps := [])
  refuse "a read without its promise" [const "min" least] (ps := [])
  -- A budget covers normal completion only.
  refuse "throw" [box, .throw (.num 1)]
  refuse "throw in a local call" [const "f" (arrow [.throw (.num 1)]), .expr (.call (.var "f") [])]
  refuse "uninitialized read" [const "a" (.var "b"), const "b" (.num 1)] (free := 0)
  refuse "uninitialized read in a local call" [const "f" (arrow [.ret (.var "b")]), const "a" (.call (.var "f") []),
    const "b" (.num 1)] (free := 1)
  refuse "unbounded recursion" recursion
  let guarded (p : PropDef) := const "box" (.obj [p])
  refuse "getter that calls the host" [guarded (.getter (.str "k") (getter [.ret (host)])), const "a" (field "box")]
  refuse "getter that throws" [guarded (.getter (.str "k") (getter [.throw (.num 1)])), const "a" (field "box")]
  refuse "setter that calls the host" [guarded (.setter (.str "k") (.mk (.fixed "k") .normal false ["v"] [.expr (host)] none)),
    .expr (.assign (.member (.var "box") (.str "k")) (.num 1))]
  -- However the program replaces the method, no later budget may use the
  -- promise: the statement that replaces it has none, so the prefix ends.
  let replace (target : Expr) (key : Expr := .str "min") := Expr.assign (.member target key) (.num 1)
  let realm := const "realm" (global "Math")
  for (name, setup, write) in [("direct write", [], Stmt.expr (replace (global "Math"))),
      ("write through an alias", [realm], .expr (replace (.var "realm"))),
      ("computed key", [], .expr (replace (global "Math") (.binary .add (.str "m") (.str "in")))),
      ("write in a local call", [const "f" (arrow [.expr (replace (global "Math"))])], .expr (.call (.var "f") [])),
      ("write in a callback", [], .expr (host [arrow [.expr (replace (global "Math"))]])),
      ("deletion", [], .expr (.delete (global "Math") (.str "min")))] do
    refuse name (setup ++ [write])
    let body := setup ++ [write, const "min" least]
    let (ready, units) ← linkUnits body
    let some cuts := Compose.scanPair promises ready units units false | throw (IO.userError s!"{name}: no scan")
    unless cuts.left.done.length == setup.length do
      throw (IO.userError s!"{name}: a budget passed the replacement")
  -- Iterating an array is a separate permission. A summary never does it.
  let (ready, units) ← linkUnits [const "list" (.arr [.str "a"]), const "copy" (.arr [.spreadArg (.var "list")])]
  let [list, copy] := units | throw (IO.userError "unexpected units")
  let some ⟨_, first⟩ := Footprint.budget? promises ready list | throw (IO.userError "no array budget")
  if (Footprint.budget? promises first.next copy).isSome then throw (IO.userError "summarized a spread")
  if (Statement.step? false promises first.next copy).isSome then throw (IO.userError "iterated without permission")
  if (Statement.step? true promises first.next copy).isNone then throw (IO.userError "lost the permitted spread")
