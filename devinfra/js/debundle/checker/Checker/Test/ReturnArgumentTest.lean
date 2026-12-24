module

import Checker.Machine.Coercion
import Checker.Machine.ReturnArgument
import Checker.Source.Installation
import Checker.Source.Method
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit Debundle.Checker ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "factory.mjs"

-- Entry spends ten ticks at the caller and eight more reaching conversion.
private def spare := 99
private def fuel := spare + 21

private def exported (linked : List (CoreJS.Module × Env)) (s : State World.probe)
    (name : String) : IO Val := do
  let some (m, env) := linked.find? (fun (m, _) => m.name == entry)
    | throw (IO.userError "missing entry")
  let some localName := m.exports.lookup name | throw (IO.userError s!"missing export {name}")
  let .ok value _ := readVar env localName s | throw (IO.userError s!"uninitialized {name}")
  return value

/-- Read the result and event order through the entry's exports. -/
private def observed (s : State World.probe) (program : Program) (display : Display) : IO String := do
  let .ok linked _ := link program (initialState World.probe program.regions display)
    | throw (IO.userError "link failed")
  let .str (.text text) ← exported linked s "result" | throw (IO.userError "missing result")
  let .str (.text events) ← exported linked s "events" | throw (IO.userError "missing events")
  return text ++ "|" ++ events

private def inspect {p tree} (cert : SourceReplayWorld.Certified p tree)
    (control : String) : IO (Except String String) := do
  let run := ReturnArgument.machineRun (some cert.view) World.probe
  let start := run p.final.startupDisplay fuel
  let a := start p.initial.installed
  let b := start cert.candidate
  if control == "first" then
    let (.unknown (.world "host function %Function.prototype.toString% is called") s,
         .unknown (.world "host function %Function.prototype.toString% is called") t) := (a,b)
      | throw (IO.userError "opened the first argument")
    unless (StateMatch.probe s t).isSome do throw (IO.userError "different refusal states")
    return .error "first"
  if control == "missing" then
    let (.unknown (.model "unverified ordinary callable source") _,
         .unknown (.model "unverified ordinary callable source") _) := (a,b)
      | throw (IO.userError "expected missing source refusal")
    return .error "missing"
  if control == "early" || control == "late" then
    let (.throw (.str (.text x)) s, .throw (.str (.text y)) t) := (a,b)
      | throw (IO.userError "missing abrupt completion")
    unless x == y && (StateMatch.probe s t).isSome do throw (IO.userError "different throws")
    let .ok linked _ := link cert.candidate (initialState World.probe cert.candidate.regions p.final.startupDisplay)
      | throw (IO.userError "link failed")
    let .str (.text events) ← exported linked t "events" | throw (IO.userError "missing effects")
    unless x == events do throw (IO.userError "continued after throw")
    return .error x
  let .unknown (.world "host function %Function.prototype.toString% is called") _ :=
      Machine.runProgram World.probe p.final.startupDisplay fuel cert.candidate
    | throw (IO.userError "expected stock refusal")
  let .unknown (.model "stale callable display") _ :=
      run [] fuel cert.candidate | throw (IO.userError "stale display accepted")
  let (.ok () beforeState, .ok () state) := (a, b)
    | throw (IO.userError "startup did not finish normally")
  unless (StateMatch.probe beforeState state).isSome do throw (IO.userError "startup states differ")
  if control == "wrapper" then
    let .ok linked _ := link cert.candidate (initialState World.probe cert.candidate.regions p.final.startupDisplay)
      | throw (IO.userError "link failed")
    let .str (.text text) ← exported linked state "result" | throw (IO.userError "missing result")
    let .str (.text custom) ← exported linked state "custom" | throw (IO.userError "missing override")
    return .ok (text ++ "|" ++ custom)
  let before ← observed beforeState p.initial.installed p.final.startupDisplay
  let after ← observed state cert.candidate p.final.startupDisplay
  unless before == after do throw (IO.userError "export changed")
  return .ok after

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
    let some file := tree.files.get? target | throw (IO.userError "missing moved file")
    for text in [none, file.sourceText.map (·.replace "live" "lost")] do
      let stale := {tree with files := tree.files.insert target {file with sourceText := text}}
      if (SourceReplayWorld.check p stale).isOk then throw (IO.userError "invalid readback accepted")
    match ← inspect cert control with
    | .ok result =>
      IO.FS.writeFile (root / "result") result
      return .ok ()
    | .error why => return .error why
  if control == "normal" || control == "wrapper" then IO.ofExcept verdict
  else
    let .error reason := verdict | throw (IO.userError "unexpected promotion")
    IO.FS.writeFile (root / "result") reason
