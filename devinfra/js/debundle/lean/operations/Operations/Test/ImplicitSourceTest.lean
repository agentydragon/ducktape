module

import Operations.Machine.ArgumentSource
import Operations.Source.Installation
import EsmSplit.CoreJS.Equivalence.StateMatch
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "factory.mjs"
private def world := HostPremises.ecmascript.specialize World.probe

private instance : DecidableEq world.σ := inferInstanceAs (DecidableEq Unit)

private def sameResult : Res world Val → Res world Val → Bool
  | .ok x s, .ok y t | .throw x s, .throw y t => x == y && (StateMatch.state s t).isSome
  | .unknown a s, .unknown b t => a == b && (StateMatch.state s t).isSome
  | _, _ => false

/-- Only the selected conversion receives the authenticated call. A spread
leaves one preceding argument frame, regardless of the number of values. -/
private def checkPosition {p tree} (view : LiveClosureSource.View p tree)
    (id : Nat) (env : Env) (expr : Expr) (s : State world) (pos : ArgumentSource.Position)
    (result : Res world Val) : IO Unit := do
  let run := fun position (dispatch : Nat → Call world) =>
    inRegion id (ArgumentSource.seek position dispatch 100 (.expr env expr, []) >>= Machine.Ret.val?)
  let (budget, others) : Nat × List ArgumentSource.Position := match pos with
    | .root => (95, [.argument 0, .argument 1])
    | .argument _ => (80, [.root, .argument 0, .argument 2])
  let dispatch : Nat → Call world := fun n f base args =>
    if n == budget then LiveClosureSource.dispatchWith view n f base args else unknown "wrong conversion budget"
  unless sameResult result (run pos dispatch s) do throw (IO.userError "lost the conversion budget")
  let .unknown (.model "stale callable display") _ :=
      run pos (LiveClosureSource.dispatchWith view) {s with display := []}
    | throw (IO.userError "machine ignored stale display")
  let stock := inRegion id (Machine.run 100 (.expr env expr, []) >>= Machine.Ret.val?) s
  let .unknown (.world "host function %Function.prototype.toString% is called") _ := stock
    | throw (IO.userError "machine skipped stock refusal")
  for other in others do
    unless sameResult stock (run other (LiveClosureSource.dispatchWith view) s) do
      throw (IO.userError "source dispatch escaped the selected conversion")

private def observe {p tree} (view : LiveClosureSource.View p tree) (program : Program)
    (control : String) : IO String := do
  let .ok linked ready := link program (initialState world program.regions p.final.startupDisplay)
    | throw (IO.userError "link failed")
  let (id, .decl .const _ expr, env) :: prior := (unitsOf linked).reverse
    | throw (IO.userError "expected const initializer")
  let .ok () s := Machine.runUnits 100 prior.reverse ready | throw (IO.userError s!"{control}: setup stopped")
  let (pos, run) : ArgumentSource.Position × M world Val ← match expr with
    | .binary .. =>
      let convert := ArgumentSource.seek (W := world) .root (LiveClosureSource.dispatchWith view) 100 (.expr env expr, [])
      pure (.root, convert >>= Machine.Ret.val?)
    | .call f (first :: .binary op l r :: rest) =>
      let site : ArgumentSource.Site := ⟨f, [first], op, l, r, rest⟩
      pure (.argument 1, site.machine (some view) env 100)
    | _ => throw (IO.userError "expected a root or second argument binary expression")
  let outcome := inRegion id run s
  if control == "plain" || control == "spread" then checkPosition view id env expr s pos outcome
  let result ← match outcome with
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
