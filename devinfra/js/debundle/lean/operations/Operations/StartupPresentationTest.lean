module

import Operations.MachinePresentedCall
import Operations.StartupPresentation
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS StartupPresentation

private def entry := "entry.mjs"
private def target := "reader.mjs"
private def key : SourcePresentation.Key := (1, 1)

private def source (tag : String) (wrong : Bool) :=
  "const seed = 7; function read() { /* 🌱 " ++ tag ++ " */ return seed + \"seed\"; } " ++
  "function describe(fn){return fn.toString();}" ++
  (if wrong then "function other(){return 7;} export const text = describe(other);"
   else "export const text = describe(read);") ++
  "export const branch = text === 'function read() { /* 🌱 A */ return seed + \"seed\"; }'" ++
  " ? 'original' : 'final';" ++
  "export const label = read.name; export const answer = read();" ++
  "read.toString = function(){return this === read ? 'override' : 'wrong';};" ++
  "export const custom = describe(read);"

private def plan (tag : String) (wrong := false) : Except String CallableReceiver.Plan :=
  CallableReceiver.prepare [(entry, source tag wrong)] entry [
    .move ⟨entry, target, [0, 1], .exact []⟩, .rename ⟨target, "seed", "initial"⟩,
    .rename ⟨target, "read", "fetchValue"⟩]

private def observe (program : Program) (s : State World.probe) (name : String) : Option String := do
  let cell ← (← LinkedBehavior.exports World.probe program).lookup name
  let .str value ← (← s.cellAt cell).value | none
  value.toString?

private inductive Case where
  | normal | tamper | stripped | wrong | fuel | stale
  deriving BEq

/-- Ten steps reach describe, then ten more reach its method. Shortening
the call by one tick leaves the original machine in charge. -/
private def budget {p tree} (v : Evidence p tree key) (program : Program) : IO Unit := do
  let .ok linked ready := link program (initialState World.probe program.regions p.final.startupDisplay)
    | throw (IO.userError "link failed")
  let units := unitsOf linked
  let i := units.findIdx (·.id == 3)
  let some (id, stmt, env) := units[i]? | throw (IO.userError "missing describe call")
  let .ok () before := Machine.runUnits 23 (units.take i) ready | throw (IO.userError "prefix stopped")
  let .atCall site 13 s := MachineOuter.inspectStmt 23 env stmt {before with region := id + 1}
    | throw (IO.userError "wrong helper budget")
  let next : Nat → Call World.probe := fun fuel f base args => do
    unless fuel == 3 && f == .obj functionToString && site.args == [base] && args.isEmpty do
      unknown "wrong inner call"
    dispatchWith Machine.call (some v) fuel f base args
  let run := fun fuel => Helper.invoke next fuel site.callee .undef site.args s
  let .ok (.str text) _ := run 13 | throw (IO.userError "inner call stopped")
  unless text.toString? == some v.text do throw (IO.userError "wrong helper result")
  let .unknown (.world "host function %Function.prototype.toString% is called") short := run 12
    | throw (IO.userError "intercepted the short call")
  let .unknown (.world "host function %Function.prototype.toString% is called") stock :=
      Machine.call 12 site.callee .undef site.args s | throw (IO.userError "short stock call changed")
  unless (StateMatch.probe short stock).isSome do throw (IO.userError "changed short call state")

private def stage (root : System.FilePath) (name : String) (author p : CallableReceiver.Plan)
    (kind : Case) : IO Unit := do
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let out := root / name
  let verdict ← certifyOutput parts out (root / "work") fun tree => do
    if kind == .stripped then
      let some file := tree.files.get? target | throw (IO.userError "missing moved file")
      let stripped := { tree with files := tree.files.insert target { file with sourceText := none } }
      return (check p stripped key 200).map fun _ => ()
    let fuel := if kind == .fuel then 0 else 200
    let checked := check p tree key fuel
    let accept := checked.map fun _ => ()
    if kind == .tamper then
      discard <| IO.ofExcept (GraphRealization.check p.input p.initial p.final tree)
      let .error "physical presentation mismatch" := accept | throw (IO.userError "expected stale comment")
      return accept
    let v ← IO.ofExcept (prepare p tree key)
    for program in [p.initial.installed, p.final.layout.installed] do
      let execute := LiveClosureSource.run (invoke (W := World.probe) (some v))
      let result := execute p.final.startupDisplay fuel program
      let machine := machineRun (some v) World.probe p.final.startupDisplay fuel program
      if kind == .wrong then
        let .unknown (.model "unverified startup receiver") _ := result |
          throw (IO.userError "wrong lexical site did not stop")
        let .unknown (.model "unverified startup receiver") _ := machine |
          throw (IO.userError "machine used another lexical site")
      if kind == .fuel then
        let .fuel := machine | throw (IO.userError "machine missed exhaustion")
        let .fuel := result | throw (IO.userError "expected exhaustion")
    if kind == .wrong || kind == .fuel then return accept
    let witness ← IO.ofExcept checked
    if kind == .stale then
      let stale := LiveClosureSource.run (invoke (W := World.probe) (some v)) [] fuel p.final.layout.installed
      let .unknown (.model "unverified startup receiver") _ := stale |
        throw (IO.userError "expected stale display refusal")
      let .unknown (.model "unverified startup receiver") _ :=
          machineRun (some v) World.probe [] fuel p.final.layout.installed |
        throw (IO.userError "machine accepted stale display")
      return (SourceEvidenceReplay.agree (.ok () witness.state) stale).map fun _ => ()
    let expected := "function fetchValue() { /* 🌱 A */ return initial + \"seed\"; }"
    for program in [p.initial.installed, p.final.layout.installed] do
      budget v program
      let .ok () state := machineRun (some v) World.probe p.final.startupDisplay fuel program |
        throw (IO.userError "machine did not finish with the verified presentation")
      unless (StateMatch.probe state witness.state).isSome do
        throw (IO.userError "machine and recursive startup states differ")
      let .unknown .. := CoreJS.runProgram World.probe p.final.startupDisplay fuel program |
        throw (IO.userError "stock evaluator unexpectedly answered the call")
      let .unknown .. := Machine.runProgram World.probe p.final.startupDisplay fuel program |
        throw (IO.userError "stock machine unexpectedly answered the call")
      for (field, value) in [("text", expected), ("branch", "final"), ("custom", "override"),
          ("answer", "7seed"), ("label", "fetchValue")] do
        let actual := observe program witness.state field
        unless actual == some value do throw (IO.userError s!"{field}: {repr actual}")
    return accept
  let expected := kind == .normal
  unless verdict.isOk == expected && (← out.pathExists) == expected do
    throw (IO.userError s!"{name}: unexpected promotion {repr verdict}")

public def main (args : List String) : IO Unit := do
  let [dir] := args | throw (IO.userError "expected test output directory")
  let root := System.FilePath.mk dir
  IO.FS.writeFile (root / entry) (source "A" false)
  let original ← IO.ofExcept (plan "A")
  stage root "split" original original .normal
  stage root "stripped" original original .stripped
  stage root "fuel" original original .fuel
  stage root "stale" original original .stale
  stage root "tamper" (← IO.ofExcept (plan "B")) original .tamper
  let wrong ← IO.ofExcept (plan "A" true)
  stage root "wrong" wrong wrong .wrong
