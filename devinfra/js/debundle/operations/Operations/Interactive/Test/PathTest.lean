module

import Operations.Interactive.Path
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.InteractivePath CoreJS.InteractivePath.Schedule
open EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.InteractivePath

private abbrev host : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "options", s => some (.identity "options", s ++ ["options"])
    | .binding "decide", s => some (.identity "decide", s ++ ["decide"])
    | .property "options" "seed", s => some (.number (Float.toBits 1), s ++ ["seed"])
    | _, _ => none
  talk := fun
    | .host "decide" (.prim .undef) [.prim (.num _)] false, s =>
      (.done (.prim (.bool true)), s ++ ["answer"])
    | _, s => (.unknown "unexpected interaction", s)

private def answers : Event → List Reply
  | .get (.host "options") (.str "seed") => [.returned (.num 5), .raised (.str "read failed")]
  | .call (.host "decide") .undef [_] => [.returned (.bool false), .raised (.str "offline")]
  | _ => []

private def graph (arg denied : String) : IO GraphState := do
  let text := "const config = options; const f = decide; export let live = 0; " ++
    "const initial = config.seed; live = initial; const result = f(" ++ arg ++ "); " ++
    "if (result) { live = 1; } else { " ++ denied ++ " }"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] "entry.mjs" input)

private def linkedPath (p : Program) (d : Display) (fuel : Nat) (plan : List Nat) :
    Except String (LinkedPath p host d fuel) := do
  return ⟨(← checkLink p).forWorld host d, plan⟩

private def comparePrograms (p q : Program) (d : Display) (fuel : Nat) (reports : Event → List Reply)
    (left right : List Nat := [3, 1]) : Except String (CheckedPaths p q host d fuel reports []) := do
  CheckedPaths.check (← linkedPath p d fuel left) (← linkedPath q d fuel right) reports [] exactState

/-- The plans count rows independently; they must meet at the same request
with the same live state. A user throw is a real ending even if a call remains. -/
private def planControls : IO Unit := do
  let empty := Program.single []
  let _ ← IO.ofExcept (comparePrograms empty empty [] 0 answers [] [])
  let row (id : Nat) (dest : Name) : Nat × Stmt :=
    (id, .decl .const dest (.get (.prim (.globalRef "options") []) (.str "seed")))
  let pad : Nat × Stmt := (3, .expr .null)
  let get := row 0 "a"
  let rest := [row 1 "b", row 2 "c"]
  let program (body : List (Nat × Stmt)) : Program := ⟨"main", [⟨"main", [], body, [("c","c")]⟩]⟩
  let left := program (get :: pad :: rest)
  let right := program (pad :: get :: rest)
  let _ ← IO.ofExcept (comparePrograms left right [] 100 answers [0,1,0] [1,0,0])
  if (comparePrograms left right [] 100 answers [0,1,0] [0,1,0]).isOk then
    throw (IO.userError "ignored the candidate's offsets")
  let failed := program [get, (3, .throw (.str "gap")), row 2 "c"]
  let hit ← IO.ofExcept (comparePrograms failed failed [] 100 answers [0,1] [0,1])
  let .ask _ _ resume := hit.source.tree | throw (IO.userError "lost first read")
  let some (.finish (.throw (.str "gap") stopped)) := resume .production
    | throw (IO.userError "lost user throw between sites")
  unless stopped.world.state == ["options", "seed"] do throw (IO.userError "ran beyond the throw")

public def main : IO Unit := do
  planControls
  let a ← graph "live + 2" "live = 7;"
  let b ← graph "live + (1 + 1)" "live = 7;"
  let cert ← IO.ofExcept (comparePrograms a.installed b.installed [] 100 answers)
  let move := Operation.move ⟨"entry.mjs", "config.mjs", [0], .exact []⟩
  let moved ← IO.ofExcept ((applyAll (·.apply · []) b [move]).mapError toString)
  let _ ← IO.ofExcept (comparePrograms a.installed moved.layout.installed moved.startupDisplay 100 answers)
  let target := b.installed
  let redirected := {target with modules := target.modules.map fun m =>
    if m.name == target.entry then {m with exports := [("live", "initial")]} else m}
  unless comparePrograms a.installed redirected [] 100 answers matches .error "changed entry bindings" do
    throw (IO.userError "accepted a different live export cell")
  let _paired := cert.equivalent
  let _production := cert.production
  let some cell := cert.names.lookup "live" | throw (IO.userError "missing live export")
  let tree := cert.source.tree
  let .ask (.get (.host "options") (.str "seed")) before read := tree
    | throw (IO.userError "did not reach property")
  let partialPath : Tree host := .ask (.get (.host "options") (.str "seed")) before fun
    | .production => read .production
    | _ => none
  unless check (exactState (W := host)) (protocol answers [] [cell]) 2 tree partialPath matches
      .error "missing reply" do throw (IO.userError "accepted missing reply")
  unless before.world.state == ["options", "decide"] do throw (IO.userError "prefix effects lost")
  let some (.ask (.call (.host "decide") .undef [.num actual]) dispatched finish) := read .production
    | throw (IO.userError "production read did not reach the call")
  unless actual == 3 && dispatched.world.state == ["options", "decide", "seed"] do
    throw (IO.userError "lost production read value or effects")
  let some (.finish (.ok () machine)) := finish .production | throw (IO.userError "production path stopped")
  let .ok () direct := Machine.runUnits 100 (unitsOf cert.source.link.linked) cert.source.link.ready
    | throw (IO.userError "machine stopped")
  unless (StateMatch.state machine direct).isSome do throw (IO.userError "production path changed the final state")
  let some (.finish (.throw (.str "read failed") stopped)) := read (.raised (.str "read failed"))
    | throw (IO.userError "read exception did not stop the path")
  unless (StateMatch.state stopped before).isSome do throw (IO.userError "raised read ran its continuation")
  let misplaced ← IO.ofExcept (linkedPath a.installed [] 100 [3, 2])
  let .ask _ _ wrong := misplaced.tree | throw (IO.userError "lost read before wrong call position")
  unless wrong (.returned (.num 5)) matches some (.finish (.unknown (.model _) _)) do
    throw (IO.userError "accepted a call position in the suffix")
  let some (.ask (.call (.host "decide") .undef [.num n]) mid decide) := read (.returned (.num 5))
    | throw (IO.userError "did not resume to second site")
  unless n == 7 && mid.cellAt cell == some ⟨some (.num 5), true⟩ do
    throw (IO.userError "later operands did not use first reply")
  let some (.finish (.throw (.str "offline") after)) := decide (.raised (.str "offline"))
    | throw (IO.userError "lost abrupt answer")
  unless after.cellAt cell == mid.cellAt cell do throw (IO.userError "throw ran suffix")
  let some (.finish (.ok () last)) := decide (.returned (.bool false))
    | throw (IO.userError "lost denial")
  unless last.cellAt cell == some ⟨some (.num 7), true⟩ do throw (IO.userError "lost suffix write")
  let mutated ← graph "live + 2" "if (live === 5) throw 'denial'; live = 7;"
  let _ ← IO.ofExcept (comparePrograms a.installed mutated.installed [] 100 (fun _ => []))
  unless comparePrograms a.installed mutated.installed [] 100 answers matches
      .error "incomplete or different paths" do throw (IO.userError "accepted missed denial")
  let gap ← graph "live + 2" "missing();"
  if (comparePrograms gap.installed gap.installed [] 100 answers).isOk then
    throw (IO.userError "accepted matching stops")
  if (comparePrograms a.installed a.installed [] 0 answers).isOk then
    throw (IO.userError "accepted exhaustion")
