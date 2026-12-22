module

import Operations.Machine.PresentedCall
import EsmSplit.CoreJS.Modules.CheckedLink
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
      return (prepare p stripped key).map fun _ => ()
    let prepared := prepare p tree key
    if kind == .tamper then
      discard <| IO.ofExcept (GraphRealization.check p.input p.initial p.final tree)
      let .error "physical presentation mismatch" := prepared | throw (IO.userError "expected stale comment")
      return prepared.map fun _ => ()
    let v ← IO.ofExcept prepared
    let ⟨candidate, _, _⟩ ← IO.ofExcept v.realized.output
    let fuel := if kind == .fuel then 0 else 200
    let display := if kind == .stale then [] else p.final.startupDisplay
    let run := machineRun (some v) World.probe display fuel
    match run p.initial.installed, run candidate with
    | .fuel, .fuel =>
      unless kind == .fuel do throw (IO.userError "unexpected exhaustion")
      return .error "startup exhausted"
    | .unknown (.model "unverified startup receiver") _, .unknown (.model "unverified startup receiver") _ =>
      unless kind == .wrong || kind == .stale do throw (IO.userError "unexpected receiver refusal")
      return .error "unverified startup receiver"
    | .ok () before, .ok () after =>
      unless (StateMatch.probe before after).isSome do throw (IO.userError "startup states differ")
      let expected := "function fetchValue() { /* 🌱 A */ return initial + \"seed\"; }"
      for (program, state) in [(p.initial.installed, before), (candidate, after)] do
        budget v program
        let .unknown (.world "host function %Function.prototype.toString% is called") _ :=
            Machine.runProgram World.probe display fuel program |
          throw (IO.userError "missing stock source refusal")
        for (field, value) in [("text", expected), ("branch", "final"), ("custom", "override"),
            ("answer", "7seed"), ("label", "fetchValue")] do
          let actual := observe program state field
          unless actual == some value do throw (IO.userError s!"{field}: {repr actual}")
      return .ok ()
    | _, _ => throw (IO.userError s!"{name}: unexpected machine outcomes")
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
