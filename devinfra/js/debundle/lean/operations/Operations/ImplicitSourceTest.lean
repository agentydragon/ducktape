module

import Operations.ArgumentSource
import Operations.ImplicitSource
import Operations.SourceReplayWorld
import EsmSplit.CoreJS.StateMatch
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "factory.mjs"
private def world := HostPremises.ecmascript.specialize World.probe

private def expectRoute {p tree} (view : LiveClosureSource.View p tree) (op : BinOp)
    (expectMachine : Bool) (x y : Val) : M world Val := fun s =>
  match ImplicitSource.machine? view 99 op x y s with
  | some result =>
    if expectMachine then result.val else unknown "unexpected machine conversion" s
  | none =>
    if expectMachine then unknown "missing machine conversion" s
    else applyBinary (RecursiveSource.call (some view) 99) op x y s

private instance : DecidableEq world.σ := inferInstanceAs (DecidableEq Unit)

private def sameResult : Res world Val → Res world Val → Bool
  | .ok x s, .ok y t | .throw x s, .throw y t => x == y && (StateMatch.state s t).isSome
  | .unknown a s, .unknown b t => a == b && (StateMatch.state s t).isSome
  | _, _ => false

private def checkArgument {p tree} (view : LiveClosureSource.View p tree) (site : ArgumentSource.Site)
    (id : Nat) (env : Env) (control : String) (pre : List LinkedUnit) (ready audit : State world) : IO Unit := do
  let .ok () s := Machine.runUnits 100 pre ready | throw (IO.userError s!"{control}: machine setup stopped")
  unless (StateMatch.state s audit).isSome do throw (IO.userError s!"{control}: setup mismatch")
  let result := inRegion id (site.machine (some view) env 100) s
  unless sameResult result (inRegion id (site.run (some view) env 100) audit) do
    throw (IO.userError s!"{control}: argument result or state mismatch")
  if control == "plain" || control == "spread" then
    -- The first argument puts one frame on the stack in both fixtures.
    let dispatch : Nat → Call world := fun n f base args =>
      if n == 80 then LiveClosureSource.dispatchWith view n f base args else unknown "wrong conversion budget"
    unless sameResult result (inRegion id (site.machineWith dispatch env 100) s) do
      throw (IO.userError "lost the conversion budget")
    let .unknown (.model "stale callable display") _ :=
        inRegion id (site.machine (some view) env 100) {s with display := []}
      | throw (IO.userError "machine ignored stale display")
    let stock := inRegion id (site.machine (p := p) (tree := tree) none env 100) s
    let .unknown (.world "host function %Function.prototype.toString% is called") _ := stock
      | throw (IO.userError "machine skipped stock refusal")
    for i in [0, 2] do
      let wrong := ArgumentSource.seek (W := world) i (LiveClosureSource.dispatchWith view) 100 (.expr env site.expr, [])
      unless sameResult stock (inRegion id (wrong >>= Machine.Ret.val?) s) do
        throw (IO.userError "machine enabled the wrong argument")

/-- Run through the last declaration with the ordinary linker and evaluator;
only the binary site in its initializer receives the opt-in call. -/
private def observe {p tree} (view : LiveClosureSource.View p tree) (program : Program)
    (control : String) : IO String := do
  let .ok linked ready := link program (initialState world program.regions p.final.startupDisplay)
    | throw (IO.userError "link failed")
  let (id, .decl .const _ expr, env) :: prior := (unitsOf linked).reverse
    | throw (IO.userError "expected const initializer")
  let .ok () s := runUnits 100 prior.reverse ready | throw (IO.userError s!"{control}: setup stopped")
  let run : Option (LiveClosureSource.View p tree) → M world Val ← match expr with
    | .binary op l r =>
      let expectMachine := ["plain", "alias", "other", "missing"].contains control
      pure fun source => inRegion id (match source with
        | some v => ImplicitSource.operands 99 env l r (expectRoute v op expectMachine)
        | none => ImplicitSource.binary (p := p) (tree := tree) none 99 env op l r)
    | .call f (first :: .binary op l r :: rest) =>
      let site : ArgumentSource.Site := ⟨f, [first], op, l, r, rest⟩
      checkArgument view site id env control prior.reverse ready s
      pure fun source => inRegion id (site.run source env 100)
    | _ => throw (IO.userError "expected a root or second argument binary expression")
  if control == "plain" then
    let .unknown (.world "host function %Function.prototype.toString% is called") _ := run none s
      | throw (IO.userError "expected stock source refusal")
    let .unknown (.model "stale callable display") _ := run (some view) { s with display := [] }
      | throw (IO.userError "expected stale display refusal")
  let result ← match run (some view) s with
    | .ok (.str (.text text)) after => pure ("return:" ++ text, after)
    | .throw (.str (.text text)) after => pure ("throw:" ++ text, after)
    | .unknown (.model why) _ =>
      if control == "missing" && why == "unverified ordinary callable source" then return "missing"
      else throw (IO.userError why)
    | _ => throw (IO.userError "expected string result or throw")
  let (answer, after) := result
  let .ok (.str (.text log)) _ := readVar env "events" after | throw (IO.userError "missing effects")
  return answer ++ "|" ++ log

public def main (args : List String) : IO Unit := do
  let [dir, control] := args | throw (IO.userError "expected directory and control")
  let root := System.FilePath.mk dir
  let source ← IO.FS.readFile (root / entry)
  let p ← IO.ofExcept (CallableReceiver.prepare [(entry, source)] entry
    [.move ⟨entry, target, [1], .exact []⟩, .rename ⟨entry, "marker", "shown"⟩])
  let parts ← p.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput parts (root / "split") (root / "work") fun tree => do
    let cert ← IO.ofExcept (SourceReplayWorld.check p tree)
    let before ← observe cert.view p.initial.installed control
    let after ← observe cert.view cert.candidate control
    unless before == after do throw (IO.userError "coercion changed after move")
    IO.FS.writeFile (root / "result") before
    if before == "missing" then return .error "unverified receiver"
    return .ok ()
  if control == "missing" then
    let .error "unverified receiver" := verdict | throw (IO.userError "missing source accepted")
    if ← (root / "split").pathExists then throw (IO.userError "published refused output")
  else IO.ofExcept verdict
