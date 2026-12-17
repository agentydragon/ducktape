module

import Operations.InterleavedPrograms

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Both writers report "written". The second writes true and throws;
only the caught path initializes result and runs the suffix. -/
private abbrev host (propagate : Bool) : World where
  σ := List Nat × List Bool
  init := ([], [])
  step := fun _ _ _ st => (.unknown "unexpected primitive", st)
  talk := fun
    | .host "save" _ [.handle k] false, (saved, []) => (.done (.prim .undef), (saved ++ [k], []))
    | .host "register" _ [.handle k] false, st => (.call (.handle k) (.prim .undef) [], st)
    | .value (.prim (.str "written")), ([a, b], []) =>
      (.call (.handle b) (.prim .undef) [], ([a, b], [false]))
    | .threw (.prim (.str "written")), ([a, b], [false]) =>
      let answer := WVal.prim (.str "written")
      (if propagate then .throw answer else .done answer, ([a, b], [false, true]))
    | _, st => (.unknown "unexpected writer delivery", st)

/-- Move only the captured cell and its writers to a provider. -/
private def programs (mutant : Bool) : Program × Program :=
  let defs : List (Nat × Stmt) := [
    (0, .decl .let_ "live" (.bool false)),
    (1, .funDecl (InterleavedCallbacks.writer "first" false false)),
    (2, .funDecl (InterleavedCallbacks.writer "second" true true))]
  let rest : List (Nat × Stmt) := [
    (3, .decl .const "registerFn" (.host "register")),
    (4, .decl .const "alias" (.var "first")),
    (5, .decl .const "a" (.call (.host "save") [.var "first"])),
    (6, .decl .const "b" (.call (.host "save") [.var "second"])),
    (7, .decl .const "result" (.call (.var "registerFn") [.var "alias"])),
    (8, .decl .const "seen" (if mutant then .bool false else .var "live"))]
  let imports := [("live", "live"), ("first", "first"), ("second", "second")]
  let outputs := [("seen", "seen"), ("result", "result")]
  (⟨"entry", [⟨"entry", [], defs ++ rest, outputs⟩]⟩,
   ⟨"entry", [⟨"provider", [], defs, imports⟩, ⟨"entry", [⟨"provider", imports⟩], rest, outputs⟩]⟩)

private def check (propagate : Bool) : IO Unit := do
  let (source, split) := programs false
  let (_, mutant) := programs true
  let w := host propagate
  let pair ← IO.ofExcept (checkProbePair source split)
  -- Five active declarations precede the lexical call. Two deliveries
  -- leave the sixteen ticks required for the last writer.
  let ⟨cut, _⟩ ← IO.ofExcept (MachineDirectCall.shared pair w [] 14 5)
  let [(_, env)] := pair.before.linked | throw (IO.userError "expected one source module")
  let some live := env.vars.lookup "live" | throw (IO.userError "missing shared cell")
  let some seen := env.vars.lookup "seen" | throw (IO.userError "missing suffix cell")
  let .ok (.obj first) _ := readVar env "first" cut.atCall | throw (IO.userError "missing first writer")
  let .ok (.obj second) _ := readVar env "second" cut.atCall | throw (IO.userError "missing second writer")
  let ([i, j], []) := cut.atCall.world.state | throw (IO.userError "expected two saved slots")
  unless cut.callee == .host "register" && cut.argument == .obj first && first != second &&
      cut.atCall.world.handed[i]? == some first && cut.atCall.world.handed[j]? == some second &&
      cut.atCall.cellAt live == some ⟨some (.bool false), true⟩ do
    throw (IO.userError "changed registration operands or saved writers")
  let reply := cut.production
  let delivered ← match reply with
    | .ok (.str "written") s =>
      if propagate then throw (IO.userError "swallowed the second writer's throw")
      pure s
    | .throw (.str "written") s =>
      unless propagate do throw (IO.userError "failed to catch the second writer's throw")
      pure s
    | _ => throw (IO.userError "unexpected registration reply")
  unless delivered.world.state == ([i, j], [false, true]) &&
      delivered.world.handed == cut.atCall.world.handed &&
      delivered.cellAt live == some ⟨some (.bool true), true⟩ &&
      delivered.cellAt cut.result == some ⟨none, false⟩ && delivered.cellAt seen == some ⟨none, false⟩ do
    throw (IO.userError "lost a report or write, or resumed before the reply")
  let resumed ← match cut.resume reply with
    | .ok () s =>
      unless !propagate && s.cellAt cut.result == some ⟨some (.str "written"), false⟩ &&
          s.cellAt seen == some ⟨some (.bool true), false⟩ do
        throw (IO.userError "the resumed suffix missed the shared write")
      pure s
    | .throw (.str "written") s =>
      unless propagate && (StateMatch.state delivered s).isSome do
        throw (IO.userError "propagation changed the throw state")
      pure s
    | _ => throw (IO.userError "unexpected resumption")
  for p in [source, split] do
    match Machine.runProgram w [] 29 p with
    | .ok () t =>
      unless !propagate && (StateMatch.state resumed t).isSome do
        throw (IO.userError "program completion differs from resumption")
    | .throw (.str "written") t =>
      unless propagate && (StateMatch.state resumed t).isSome do
        throw (IO.userError "program throw differs from resumption")
    | _ => throw (IO.userError "unexpected program outcome")
  -- The changed read is invisible on propagation but observable after a catch.
  match Machine.runProgram w [] 29 mutant with
  | .throw (.str "written") t =>
    unless propagate && (StateMatch.state resumed t).isSome do
      throw (IO.userError "mutation changed the path before the suffix")
  | .ok () t =>
    unless !propagate && (StateMatch.state (resumed.assign seen (.bool false)) t).isSome do
      throw (IO.userError "mutation did not change exactly the suffix observation")
  | _ => throw (IO.userError "unexpected mutant outcome")
  let changed ← IO.ofExcept (checkProbePair source mutant)
  let .error "changed suffix" := MachineDirectCall.shared changed w [] 14 5
    | throw (IO.userError "expected refusal at the differing suffix")

def main : IO Unit := do
  check false
  check true

end
