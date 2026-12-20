module

import Operations.Reference
import Operations.Machine.SharedPresentation
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS SharedPresentation

private def entry := "entry.mjs"
private def target := "reader.mjs"

private def declaration (tag : String) :=
  "function read(reason) { /* seed 🌱 " ++ tag ++ " */ if (reason) throw new TypeError(reason); " ++
  "return seed + (function(seed){return seed;})(1); }"

private def expected :=
  "function fetchValue(reason) { /* seed 🌱 A */ if (reason) throw new TypeError(reason); " ++
  "return initial + (function(seed){return seed;})(1); }"

private def source (tag : String) (raises : Bool) :=
  "const seed = 7; " ++ declaration tag ++
  " function describe(fn){return fn.toString();} export {read as reader};" ++
  "export function other(){return 8;}" ++
  "export const text = describe(read); export const label = read.name; export const answer = read();" ++
  "if (text === '" ++ (if raises then expected else declaration "A") ++ "') read(label);"

private def plan (tag : String) (raises : Bool) : Except String CallableReceiver.Plan :=
  CallableReceiver.prepare [(entry, source tag raises)] entry [
    .move ⟨entry, target, [0, 1], .exact []⟩,
    .rename ⟨target, "seed", "initial"⟩, .rename ⟨target, "read", "fetchValue"⟩]

private def exercise {p tree} (c : SharedPresentation.Checked p tree 1) (raises : Bool) : IO Unit := do
  let w := referenceWorld [] (some .node)
  let r ← IO.ofExcept (inspectPresented c w 200 "reader")
  let _proof := r.reflection
  match raises, r.ending with
  | false, .ok () => pure ()
  | true, .error ⟨.obj err, _⟩ =>
    let .ok (.str value) _ := getProp (Machine.call 20) (.obj err) (.str "message") r.state |
      throw (IO.userError "missing error message")
    unless value.toString? == some "fetchValue" do throw (IO.userError "stale error spelling")
  | _, _ => throw (IO.userError "unexpected reflective branch")
  let .ok (.str label, .str text) _ := c.source.reflect 20 r.cell r.state |
    throw (IO.userError "live export reflection stopped")
  unless label.toString? == some "fetchValue" && text.toString? == some expected do
    throw (IO.userError s!"unexpected spelling: {repr label.toString?}, {repr text.toString?}")
  let .ok () stale := modifyObj functionToString (fun o => { o with code := none }) r.state
    | throw (IO.userError "failed to change intrinsic after startup")
  let .unknown (.model "unverified startup receiver") _ := c.source.reflect 20 r.cell stale
    | throw (IO.userError "replayed source after the intrinsic changed")
  let .error "wrong callable origin" := inspectPresented c w 200 "other" |
    throw (IO.userError "accepted another function with the same return value")
  let .error "startup did not complete or throw" := inspectPresented c w 0 "reader" |
    throw (IO.userError "treated exhaustion as a client")

private def stage (root : System.FilePath) (name : String) (raises tamper : Bool) : IO Unit := do
  let p ← IO.ofExcept (plan "A" raises)
  let author ← if tamper then IO.ofExcept (plan "B" raises) else pure p
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let out := root / name
  let result ← certifyOutput parts out (root / "work") fun tree => do
    let checked := check p tree 1
    if tamper then
      discard <| IO.ofExcept (GraphRealization.check p.input p.initial p.final tree)
      let .error "physical presentation mismatch" := checked |
        throw (IO.userError "accepted stale source with identical syntax")
      return checked.map fun _ => ()
    exercise (← IO.ofExcept checked) raises
    return .ok ()
  unless result.isOk == !tamper && (← out.pathExists) == !tamper do
    throw (IO.userError s!"{name}: unexpected staging result {repr result}")

public def main (args : List String) : IO Unit := do
  let [dir] := args | throw (IO.userError "expected output root")
  let root := System.FilePath.mk dir
  IO.FS.writeFile (root / entry) (source "A" false)
  stage root "split" false false
  stage root "raises" true false
  stage root "stale" false true
