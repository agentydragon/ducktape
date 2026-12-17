module

import Operations.ArgumentSource
import Operations.ImplicitSource
import Operations.SourceReplayWorld
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "factory.mjs"
private def world := HostPremises.ecmascript.specialize World.probe

private def checkedBinary {p tree} (view : LiveClosureSource.View p tree) (env : Env)
    (op : BinOp) (l r : Expr) (expectMachine : Bool) : M world Val := do
  let x ← evalExpr 99 env l
  let y ← evalExpr 99 env r
  fun s =>
    match ImplicitSource.machine? view 99 op x y s with
    | some result =>
      if expectMachine then result.val else unknown "unexpected machine conversion" s
    | none =>
      if expectMachine then unknown "missing machine conversion" s
      else applyBinary (RecursiveSource.call (some view) 99) op x y s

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
        | some v => checkedBinary v env op l r expectMachine
        | none => ImplicitSource.binary (p := p) (tree := tree) none 99 env op l r)
    | .call f (first :: .binary op l r :: rest) =>
      let site : ArgumentSource.Site := ⟨f, [first], op, l, r, rest⟩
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
