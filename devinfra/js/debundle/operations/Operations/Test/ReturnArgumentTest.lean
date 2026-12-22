module

import Operations.Machine.Coercion
import Operations.Machine.FreshSource
import Operations.Machine.ReturnArgument
import Operations.Source.Allocation
import Operations.Source.Installation
import Operations.Source.Method
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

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

/-- Reconstruct the first factory allocation from the linked state in
the declaring unit's region. Compare to the actual export after startup,
including the capture; the other instance has the very same site. -/
private def origin {p tree} (cert : SourceReplayWorld.Certified p tree) (s : State World.probe)
    (program : Program) : IO String := do
  let .ok linked ready := link program (initialState World.probe program.regions p.final.startupDisplay)
    | throw (IO.userError "link failed")
  let some site := SourceAllocation.origin? cert 1 | throw (IO.userError "missing factory origin")
  let some (_, scope) := linked.find? (fun (_, env) => (env.vars.lookup "make").isSome)
    | throw (IO.userError "missing factory scope")
  let .ok (.obj fn) _ := readVar scope "make" ready | throw (IO.userError "missing factory")
  let some (id, _, _) := (unitsOf linked).find? (fun u => match u.stmt with
    | .decl .const "selected" _ => true
    | _ => false)
    | throw (IO.userError "missing allocation unit")
  let some allocation := SourceAllocation.allocate? site {ready with region := id + 1} fn (.num 7)
    | throw (IO.userError "factory allocation failed")
  let .obj receiver ← exported linked s "selected" | throw (IO.userError "missing receiver")
  let .obj other ← exported linked s "other" | throw (IO.userError "missing sibling")
  unless (allocation.observe? s receiver 20).isSome && (allocation.check? s other 20).isNone do
    throw (IO.userError "wrong allocation or capture")
  let .str (.text text) ← exported linked s "result" | throw (IO.userError "missing result")
  let .str (.text events) ← exported linked s "events" | throw (IO.userError "missing events")
  unless text.contains site.text do throw (IO.userError "missing checked spelling")
  return text ++ "|" ++ events

/-- A synthetic inherited getter returns exactly the same value as a
missing hook. The live lookup succeeds but must not certify independence. -/
private def getterControl {p tree} {cert : SourceReplayWorld.Certified p tree} {program runPrefix}
    (e : FreshSource.Entry cert program runPrefix) (k : Nat) : IO Unit := do
  let key := PropertyKey.symbol (.wellKnown .toPrimitive)
  let getter := Func.mk (.fixed "") .normal false [] [] none
  let obj : Obj := { proto := some functionProto, props := [], code := some (.closure getter e.env []) }
  let .ok addr s := alloc obj e.state | throw (IO.userError "missing getter")
  let .ok () changed := modifyObj functionProto (fun o =>
      { o with props := (key, .accessor (.obj addr) .undef false true) :: o.props }) s
    | throw (IO.userError "could not install inherited getter")
  let call := Machine.call (W := World.probe) (k + 1)
  let some _ := SourceMethod.returns? (FreshSource.lookup e call key) changed .undef changed
    | throw (IO.userError "pure getter changed the lookup result or state")
  if (ImplicitSource.read? e.addr changed key).isSome then
    throw (IO.userError "certified a getter from its return value")

private def fresh {p tree} (cert : SourceReplayWorld.Certified p tree) (program : Program)
    (installed : program = p.initial.installed ∨ program = cert.candidate) : IO String := do
  let some e := FreshSource.machineEntry? cert program installed spare 2
    | throw (IO.userError "missing fresh argument")
  let some observed := FreshSource.independent? e
    | throw (IO.userError "expected getter-independent lookup")
  have _same := observed.property.machine (spare + 2)
  let .ok (.str text) after := e.machineConversion (spare + 2)
    | throw (IO.userError "machine conversion stopped")
  unless text.toString? == some observed.val && (StateMatch.probe after e.state).isSome do
    throw (IO.userError "different conversion result or state")
  let invoke := ReturnArgument.invoke .conversion (LiveClosureSource.dispatch cert.view)
  let wrapper := fun n => invoke n (.obj e.fn) .undef [.obj e.addr] e.allocated
  let .fuel := wrapper 10 | throw (IO.userError "returned without unwinding the wrapper")
  let .ok (.str result) done := wrapper 11 | throw (IO.userError "wrapper exhausted at eleven ticks")
  unless result == text && (StateMatch.probe done e.state).isSome do
    throw (IO.userError "wrapper lost the argument or parameter state")
  getterControl e (spare + 2)
  let some cell := e.env.vars.lookup e.x | throw (IO.userError "missing parameter")
  let check := FreshSource.binding? p e.allocated e.addr e.env e.x
  if (check (e.state.assign cell (.obj e.fn))).isSome then throw (IO.userError "accepted callee as argument")
  if (check { e.state with display := [] }).isSome then throw (IO.userError "accepted stale display")
  return observed.val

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
    let original ← fresh cert p.initial.installed (.inl rfl)
    let moved ← fresh cert cert.candidate (.inr rfl)
    unless original == text && moved == text do throw (IO.userError "unexpected fresh source")
    return .ok (text ++ "|" ++ custom)
  let before ← origin cert beforeState p.initial.installed
  let after ← origin cert state cert.candidate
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
