module

import Operations.GraphRealization
import Operations.InertCrossing
import Operations.ScalarStartup
public import Operations.ScalarSchedule
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarRows

private def scopeCell (linked : List (Module × Env)) (owner name : String) : Except String Addr := do
  let some (_, env) := linked.find? (fun p => p.1.name == owner) | throw s!"missing {owner}"
  let some addr := env.vars.lookup name | throw s!"missing {name} in {owner}"
  return addr

private def checkPair (pair : CheckedProbePair p q) (expected : List Nat) (blocked : Nat) : Except String Unit := do
  unless source pair == [0,1,2,3,4] && target pair == expected do throw "wrong DFS row IDs"
  -- The facade's public initial and all named imports, including both back-edge
  -- captures, resolve to the original declarations, even in the early traversal.
  for (owner, names) in [(q.entry, ["initial"]), ("main/state.mjs", ["seed"]),
      ("main/helpers.mjs", ["state"]), ("main/startup.mjs", ["seed", "lazy"])] do
    for name in names do
      unless (← scopeCell pair.after.linked owner name) == (← scopeCell pair.before.linked p.entry name) do
        throw s!"{owner} redirected {name}"
  let ⟨alignment⟩ ← AlignedScalarRows.check pair
  have _allBounds := alignment.right.machine (w := World.probe)
  let actual := targetRows pair
  let common := (target pair).map (row pair)
  let changed := (actual.zip common).filter fun (a,b) =>
    !(a.env == b.env || OrderedMachine.supported a.stmt)
  unless changed.map (·.1.id) == [2,3] && changed.all (·.1.stmt.inert) do
    throw "expected only lazy and read to need inert scope transport"

  -- Keep lazy's code and ID but make its capture of state resolve to seed.
  let seed ← scopeCell pair.before.linked p.entry "seed"
  let redirected := fun i =>
    let u := row pair i
    if i == 2 then (u.id, u.stmt, { u.env with vars := ("state", seed) :: u.env.vars }) else u
  if (side? actual redirected).isSome then throw "accepted a redirected capture of state"

  match ScalarSchedule.check pair with
  | .error "conflicting schedule" => pure ()
  | .error why => throw s!"unexpected first obligation: {why}"
  | .ok _ => throw "expected the scalar scan to refuse the crossing"
  let effect := fun i => ScalarSchedule.effect (row pair i)
  -- Locate the refusal independently from the linked target order.
  let rank := fun i => (target pair).idxOf i + 1
  let prefixOK := fun n => ScheduleFrontier.scan effect rank {} ((source pair).take n)
  unless prefixOK blocked && !prefixOK (blocked + 1) && (effect blocked).isNone do
    throw s!"expected the first barrier refusal at original row {blocked}"

  if expected == [0,2,1,3,4] then
    let ⟨witness⟩ ← InertCrossing.check pair
    let exact := witness.exactLayout [.ecmascript]
    have _all := exact.allOutcomes
    let normal ← ScalarStartup.source p []
    have _normal := ScalarStartup.transfer exact normal (witness.checkpoint _ _ _)
  else
    let .error "changed non-inert order" := InertCrossing.check pair | throw "accepted the early seed read"

/-- Relink the files from disk. Read the row names from the linker result, independently
of the selector verdict and the file order passed to GraphInput. -/
public def main (args : List String) : IO Unit := do
  let [src, root, first] := args | throw (IO.userError "expected original source, output directory and first bare request")
  let entry := "mediated.mjs"
  let state := "main/state.mjs"
  let helpers := "main/helpers.mjs"
  let startup := "main/startup.mjs"
  let mut input : GraphInput := {}
  let mut files : ESTree.Files := {}
  for name in [entry, startup, helpers, state] do
    let source ← IO.FS.readFile ((System.FilePath.mk root) / name)
    let parsed ← IO.ofExcept (NativeJs.resolveSource source)
    files := files.insert name parsed.program
    let file ← IO.ofExcept (GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))
    input ← IO.ofExcept (input.push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let linked ← IO.ofExcept (checkLink graph.installed)
  let (modules, names, order, blocked) ← match first with
    | "state" => pure ([helpers, state, startup, entry], ["seed", "lazy", "state", "read", "initial"], [0,2,1,3,4], 2)
    | "helpers" => pure ([state, helpers, startup, entry], ["state", "seed", "lazy", "read", "initial"], [1,0,2,3,4], 1)
    | _ => throw (IO.userError s!"unexpected first request: {first}")
  let actualModules := linked.linked.map fun (m, _) => m.name
  unless actualModules == modules do
    throw (IO.userError s!"expected linked modules {modules}, got {actualModules}")
  let rows := (unitsOf linked.linked).map fun row => match row.stmt with
    | .decl _ x _ => x
    | .funDecl f => f.name
    | _ => "<other>"
  unless rows == names do
    throw (IO.userError s!"expected linked rows {names}, got {rows}")

  -- Recover the original occurrence IDs, not the per-file ordinals assigned
  -- by the independent relink above. The same parsed files supply the bodies.
  let parsed ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile src))
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let original ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [.ecmascript] entry original)
  let owners : List (String × List Nat) :=
    [(entry, []), (state, [1]), (helpers, [0,2]), (startup, [3,4])]
  let shape : Program := ⟨entry, owners.map fun (name, ids) =>
    ⟨name, [], ids.map (fun i => (i, .expr .undef)), []⟩⟩
  let decoded ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput files shape original.profile
    (some (GraphRealization.originals original)) [entry])
  let installed ← IO.ofExcept (LinkedInput.installTemplates decoded initial.templates)
  let pair ← IO.ofExcept (checkProbePair initial.installed installed)
  IO.ofExcept (checkPair pair order blocked)
