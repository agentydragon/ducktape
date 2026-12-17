module

import Operations.FreshSource
import Operations.MachineCoercion
import Operations.MachineFreshSource
import Operations.ReturnArgument
import Operations.SourceAllocation
import Operations.SourceEvidenceReplay
import Operations.SourceMethod
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def entry := "entry.mjs"
private def target := "factory.mjs"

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
  let call := RecursiveSource.call (W := World.probe) (some cert.view) (k + 1)
  let some _ := SourceMethod.returns? (FreshSource.lookup e call key) changed .undef changed
    | throw (IO.userError "pure getter changed the lookup result or state")
  if (ImplicitSource.read? e.addr changed key).isSome then
    throw (IO.userError "certified a getter from its return value")

private def fresh {p tree} (cert : SourceReplayWorld.Certified p tree) (program : Program)
    (installed : program = p.initial.installed ∨ program = cert.candidate) : IO String := do
  let some e := FreshSource.entry? cert program installed 113 2
    | throw (IO.userError "missing fresh argument")
  let some observed := FreshSource.independent? e
    | throw (IO.userError "expected getter-independent lookup")
  have _same := observed.property.result 113
  let .ok (.str text) after := e.machineConversion 113
    | throw (IO.userError "machine conversion stopped")
  unless text.toString? == some observed.val && (StateMatch.probe after e.state).isSome do
    throw (IO.userError "different conversion result or state")
  getterControl e 113
  let some cell := e.env.vars.lookup e.x | throw (IO.userError "missing parameter")
  let check := FreshSource.binding? p e.allocated e.addr e.env e.x
  if (check (e.state.assign cell (.obj e.fn))).isSome then throw (IO.userError "accepted callee as argument")
  if (check { e.state with display := [] }).isSome then throw (IO.userError "accepted stale display")
  return observed.val

private def inspect {p tree} (cert : SourceReplayWorld.Certified p tree)
    (control : String) : IO (Except String String) := do
  let invoke := fun view => ReturnArgument.call (W := World.probe) (p := p) (tree := tree) (some view)
  let (a, b) ← IO.ofExcept (LiveClosureSource.replay cert.view 120 invoke)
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
      LiveClosureSource.run (ReturnArgument.call (p := p) (tree := tree) (W := World.probe) none)
        p.final.startupDisplay 120 cert.candidate | throw (IO.userError "expected stock refusal")
  let .unknown (.model "stale callable display") _ :=
      LiveClosureSource.run (invoke cert.view) [] 120 cert.candidate | throw (IO.userError "stale display accepted")
  let ⟨state, _, _⟩ ← IO.ofExcept (SourceEvidenceReplay.agree a b)
  if control == "wrapper" then
    let .ok linked _ := link cert.candidate (initialState World.probe cert.candidate.regions p.final.startupDisplay)
      | throw (IO.userError "link failed")
    let .str (.text text) ← exported linked state "result" | throw (IO.userError "missing result")
    let .str (.text custom) ← exported linked state "custom" | throw (IO.userError "missing override")
    let original ← fresh cert p.initial.installed (.inl rfl)
    let moved ← fresh cert cert.candidate (.inr rfl)
    unless original == text && moved == text do throw (IO.userError "unexpected fresh source")
    return .ok (text ++ "|" ++ custom)
  let before ← origin cert state p.initial.installed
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
