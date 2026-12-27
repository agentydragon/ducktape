module

import Checker.Graph.Client

open CoreJS CoreJS.LinkedBehavior Debundle.Checker Debundle.Checker.EntryClient

private def arrow (params : List Name) (body : List Stmt) : Expr :=
  .func (.mk (.fixed "") .arrow false params body)

/-- The replacement captures its offset, while original keeps the old identity. -/
private def rows : List (Nat × Stmt) :=
  [(0, .decl .let_ "transform" (arrow ["x"] [.ret (.var "x")])),
   (1, .decl .const "original" (.var "transform")),
   (2, .decl .const "replace" (arrow ["offset"] [
      .expr (.assign (.var "transform")
        (arrow ["x"] [.ret (.binary .add (.var "x") (.var "offset"))])),
      .ret (.var "transform")])),
   (3, .decl .const "fail" (arrow ["reason"] [.throw (.var "reason")]))]

private def names : List ESTree.ExportBinding :=
  ["transform", "original", "replace", "fail"].map fun name => { publicName := name, localName := name }

private def source : Program := ⟨"entry", [⟨"entry", [], rows, names⟩]⟩

private def split (bindings : List ESTree.ExportBinding) : Program :=
  let imports := names.map fun e => { imported := e.publicName, localName := e.localName : ESTree.ImportBinding }
  ⟨"entry", [⟨"worker", [], rows, names⟩, ⟨"entry", [⟨"worker", imports⟩], [], bindings⟩]⟩

private def actions : List Action :=
  [.read (.live "transform"), .queueRead "transform", .call (.live "replace") [.num 3],
   .read (.saved 1), .tryCall (.live "fail") [.saved 0], .checkpoint 1, .read (.saved 1),
   .read (.live "original"), .call (.saved 0) [.num 10], .call (.saved 1) [.num 10]]

private def checkClient (p : Program) (safe : Bool) : IO Unit := do
  let .ok () start := Machine.runProgram World.probe [] 256 p
    | throw (IO.userError "startup failed")
  let entry := entryCell World.probe p
  let .fuel := EntryClient.run entry 256 [.queueRead "transform", .checkpoint 0] start
    | throw (IO.userError "ignored queued job")
  let .ok log final := EntryClient.run entry 256 actions start
    | throw (IO.userError "client failed")
  let [.value saved, .queued _, .value replacement, .value .undef, .caught reason, .drained,
       .value observed, .value original, .value (.num 10), .value (.num result)] := log.toList
    | throw (IO.userError "wrong client observations")
  unless final.jobs.isEmpty && saved == original && saved == reason && replacement != saved &&
      observed == (if safe then replacement else saved) && result == (if safe then 13 else 10) do
    throw (IO.userError "wrong identity or live read")

private def checkPair (p q : Program) (accept : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair p q)
  match Relational.certify [] pair with
  | .ok _ => unless accept do throw (IO.userError "accepted unsafe public names")
  | .error r =>
    unless !accept && (r.why matches .exports _) do throw (IO.userError (r.explain toString))

public def main : IO Unit := do
  let moved := split names.reverse
  checkPair source moved true
  checkClient source true
  checkClient moved true
  -- Initially indistinguishable; retargeting the cell loses the replacement.
  let stale := split ({ publicName := "transform", localName := "original" } :: names.tail)
  checkPair source stale false
  checkClient stale false
  -- A permutation of duplicate names changes first-match lookup.
  let duplicate := { publicName := "transform", localName := "original" } :: names
  checkPair (split duplicate) (split duplicate.reverse) false
  let aliases := { publicName := "also", localName := "transform" } :: names
  checkPair (split aliases) (split aliases.reverse) true
