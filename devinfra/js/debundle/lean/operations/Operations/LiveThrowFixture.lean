module

public import Operations.ScalarTree
public import Operations.StartupTransfer
import Operations.MachineClient

namespace EsmSplit.Approaches.Operations.LiveThrowFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit ModuleFiles

public def entry := "entry.mjs"
public def counter := "counter.mjs"

/-- Both writers move with the binding they update. Declare every output request in this batch. -/
public def ops : List Operation :=
  [.batch [⟨entry, counter, [0, 1, 2], .declared []⟩] [(entry, [counter])] .checked]

/-- Everything the post-startup client consumes is about the actual readback. -/
public structure Disk where
  input : GraphInput
  final : GraphState
  tree : Readback
  q : Program
  files : final.CertifiedOutput (GraphRealization.decode input final tree) q
  startup : StartupAt final.promises final.installed q final.startupDisplay World.probe referenceFuel
  before : CheckedLink final.installed World.probe final.startupDisplay
  after : CheckedLink q World.probe final.startupDisplay

/-- Give the client the original installed program and the program actually
reinstalled from the reread files. The callback runs before promotion. -/
public def stage (source out work : System.FilePath) (client : Disk → Except String α) :
    IO (Except String α) := do
  let parsed ← loadModule source
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program parsed.writtenImports)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  match start : GraphState.init [] entry input with
  | .error why => return .error why
  | .ok initial =>
    match applied : applyAll (·.apply · []) initial ops with
    | .error why => return .error (toString why)
    | .ok final =>
      let shape := final.checked.program.modules.map fun m =>
        (m.name, m.body.map Prod.fst, (m.imports.map (·.source)).eraseDups)
      let expected := [(entry, [3,4], [counter]), (counter, [0,1,2], [])]
      unless decide (shape.Perm expected) && final.startupDisplay.isEmpty do
        return .error s!"unexpected layout: {repr shape}"
      certifyOutput (← IO.ofExcept (ScalarTree.outputParts input final)) out work fun tree => pure do
        let ⟨physical⟩ ← GraphRealization.check input initial final tree
        let ⟨q, installed, target⟩ ← (physical.strict start applied).output
        let original ← final.originalLink
        let pair : CheckedProbePair final.installed final.layout.installed := ⟨original.link, ← final.layout.link⟩
        have ps := (GraphState.applyAll_context applied).2.2.trans (GraphState.init_promises start)
        have hw : HostPromise.Worlds final.promises World.probe := by simp [ps, HostPromise.Worlds]
        let d := final.startupDisplay
        let ⟨sourceRun⟩ ← checkLinkedStartup hw (pair.before.forWorld World.probe d)
        let layout : CheckedSchedule _ _ _ := ⟨pair, final.layout.proof⟩
        match tag : final.layout.proof with
        | .behavioral .. => throw "live counter requires an ordered layout"
        | .ordered _ =>
          have level : final.layout.proof.strength = .allOutcomes := by rw [tag]; rfl
          match hit : checkStartupAt sourceRun layout level with
          | .error why => throw why
          | .ok ⟨startup⟩ =>
            let ⟨family⟩ ← layout.publicationFamily (completed := sourceRun) (level := level)
              (by rw [hit]; rfl)
            let files := final.readback (placementOnly := false) physical.decoded
              (installed.trans (congrArg Except.ok target)) (fun _ => ⟨_, _, startup⟩)
            have published := files.publishStartup family
            have checked := published.family q installed (by rw [tag])
            have normal := sourceRun.transfer (checked.before World.probe hw d referenceFuel)
            client ⟨input, final, tree, q, ⟨published.toReadback, installed⟩, normal,
              pair.before.forWorld World.probe d, target.symm ▸ pair.after.forWorld World.probe d⟩

/-- Keep the original reader across writes and caught throws, checking its live export at each step. -/
private def exercise (ns : Name → Option Addr) : M World.probe Unit := do
  let some count := ns "count" | unknown "missing count"
  let some snapshot := ns "snapshot" | unknown "missing snapshot"
  unless ns "alias" == some count && count != snapshot do unknown "wrong alias or snapshot address"
  let reader ← MachineClient.read ns "read"
  let check (step : String) (n : Float) : M World.probe Unit := do
    unless ← lift (strictEq (← MachineClient.read ns "read") reader World.probe.hostObject) do
      unknown s!"{step}: read changed identity"
    unless (← Machine.call 128 reader .undef []) == .num n do
      unknown s!"{step}: read() did not return {n}"
    for name in ["count", "alias", "snapshot"] do
      let expected := if name == "snapshot" then 0 else n
      unless (← MachineClient.read ns name) == .num expected do
        unknown s!"{step}: expected {name} = {expected}"
  check "initial" 0
  unless (← MachineClient.invoke ns "write" 128 .undef [.num 2]) == .num 2 do
    unknown "write(2) did not return 2"
  check "write(2)" 2
  for n in ([5, 9] : List Float) do
    let caught ← MachineClient.catchUser (do
      let _ ← MachineClient.invoke ns "writeThenThrow" 128 .undef [.num n]
      unknown s!"writeThenThrow({n}) returned") pure
    unless caught == .num 7 do unknown s!"writeThenThrow({n}) did not throw 7"
    check s!"writeThenThrow({n})" n

public def observe (disk : Disk) : Except String Unit := do
  match found : disk.final.before.modules.find? (·.name == entry) with
  | none => throw "original entry missing"
  | some owner =>
    match resolved : EntryExports.resolve owner.name disk.before.linked with
    | .error why => throw why
    | .ok rows =>
      let .isTrue unique := (inferInstance : Decidable (rows.map Prod.fst).Nodup)
        | throw "duplicate original export name"
      have _same := MachineClient.installed disk.files disk.startup disk.before disk.after
        (List.mem_of_find?_eq_some found) resolved unique exercise
      for (side, result) in [("source", MachineClient.run disk.before owner.name referenceFuel exercise),
                             ("disk", MachineClient.run disk.after owner.name referenceFuel exercise)] do
        match result with
        | .ok () _ => pure ()
        | .unknown why _ => throw s!"{side}: {why}"
        | .fuel => throw s!"{side}: exhausted fuel"
        | .violated why => throw s!"{side}: violated promise: {why}"
        | .throw _ _ => throw s!"{side}: uncaught exception"

end EsmSplit.Approaches.Operations.LiveThrowFixture
