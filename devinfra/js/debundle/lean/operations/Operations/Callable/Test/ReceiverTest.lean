module

import Operations.Callable.Receiver
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles
open EsmSplit.Approaches.Operations.CallableReceiver

private def entry := "entry.mjs"
private def target := "parts/factory.mjs"
private def first := "function first() { /* a */ return 7; }"
private def second := "function second() { /* b */ return 7; }"
private def left := "function () { /* 🌱 L */ return 7; }"
private def right := "function () { /* 🌱 R */ return 7; }"

private def fixture (a b : String) (selected := "x") : Except String CallableReceiver.Plan :=
  let body := "export {}; function factory() {\n" ++ first ++ "\n" ++ second ++
    "\nreturn [first,second," ++ a ++ "," ++ b ++ "];\n}\n" ++
    "const all = factory(); export const one = all[0]; export const two = all[1];\n" ++
    "export const x = all[2]; export const y = all[3]; export const alias = x;\n" ++
    "export { " ++ selected ++ " as selected }; export let live = x; live = y;\n" ++
    "export const fresh = factory()[2];\n" ++
    "if (alias !== x || alias() !== 7 || x === y || fresh === x) throw 1;\n" ++
    "export let deferred = x; export async function later() { await 0; deferred = y; } later();\n" ++
    "export const plain = {}; export const arrow = () => 7;"
  prepare [(entry, body)] entry [.move ⟨entry, target, [1], .exact []⟩]

private def expect {plan tree n} (r : Replay plan tree n) (name text : String) :
    IO (Match r name) := do
  let some hit := lookup? r name | throw (IO.userError s!"missing receiver for {name}")
  unless hit.evidence.text == text do throw (IO.userError s!"wrong source for {name}")
  return hit

private inductive Case where
  | moved | edited | swapped | redirected
  deriving BEq

private def stage (root : System.FilePath) (label : String) (author expected : CallableReceiver.Plan)
    (kind : Case) : IO Unit := do
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput parts (root / label) (root / "work") fun tree => do
    if kind == .redirected then
      -- The same statements and objects, but another live export cell.
      let some actual := replay? author tree 200 | throw (IO.userError "invalid author split")
      let selected ← expect actual "selected" right
      let y ← expect actual "y" right
      unless selected.cell == y.cell do throw (IO.userError "expected redirected export")
      if (replay? expected tree 200).isSome then throw (IO.userError "accepted wrong export cell")
      return .error "redirected export"
    let some r := replay? expected tree 200 | throw (IO.userError s!"{label}: replay failed")
    let some owner := r.program.find target | throw (IO.userError "missing moved module")
    unless owner.body.any (·.1 == 1) do throw (IO.userError "factory did not move")
    let one ← expect r "one" first
    let two ← expect r "two" second
    if one.addr == two.addr || one.key == two.key then throw (IO.userError "merged declarations")
    -- Identical anonymous bodies can trade comments without changing
    -- the lowered graph. Neither receiver may borrow the other's text.
    if kind == .swapped then
      for name in ["x", "alias", "fresh", "selected", "y", "live", "deferred"] do
        if (lookup? r name).isSome then throw (IO.userError s!"swapped site for {name}")
      return .ok ()
    let y ← expect r "y" right
    let live ← expect r "live" right
    unless live.addr == y.addr && live.cell != y.cell do throw (IO.userError "stale live binding")
    let some xAddr := r.original.address? "x" | throw (IO.userError "missing expression")
    unless r.staged.address? "x" == some xAddr && xAddr != y.addr do
      throw (IO.userError "lost expression identity")
    let deferred ← expect r "deferred" right
    unless deferred.addr == y.addr && deferred.cell != y.cell do
      throw (IO.userError "missing reassignment after await")
    for before in [r.original.evaluated, r.staged.evaluated] do
      unless (before.cellAt deferred.cell).bind (·.value) == some (.obj xAddr) do
        throw (IO.userError "deferred export changed before the job drain")
    if keyAt? r.staged.state xAddr == some y.key then throw (IO.userError "accepted sibling key")
    if kind == .edited then
      for name in ["x", "alias", "fresh", "selected"] do
        if (lookup? r name).isSome then throw (IO.userError "edited source authenticated")
    else
      let x ← expect r "x" left
      let selected ← expect r "selected" left
      unless x.cell == selected.cell && x.addr == selected.addr do throw (IO.userError "wrong export alias")
      let other ← expect r "alias" left
      unless x.cell != other.cell && x.addr == other.addr && x.key == other.key do
        throw (IO.userError "copied alias lost its distinct cell or shared object")
      let fresh ← expect r "fresh" left
      unless fresh.key == x.key && fresh.addr != x.addr do
        throw (IO.userError "confused source identity with object identity")
    -- A simple await may lower concretely. Test the kind and absence
    -- of an ordinary source site independently of the body representation.
    for (name, kind) in [("later", CoreJS.FuncKind.asyncFn), ("arrow", .arrow)] do
      let some addr := r.staged.address? name | throw (IO.userError s!"missing {name}")
      let some (.closure f ..) := (r.staged.state.objAt addr).bind (·.code)
        | throw (IO.userError s!"expected a closure for {name}")
      unless f.kind == kind && f.sourceSite.isNone do throw (IO.userError s!"unexpected site for {name}")
    for name in ["plain", "later", "arrow", "missing"] do
      if (lookup? r name).isSome then throw (IO.userError s!"unexpected source for {name}")
    pure (.ok ())
  if kind == .redirected then
    if verdict.isOk || (← (root / label).pathExists) then throw (IO.userError "published wrong export")
  else IO.ofExcept verdict

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let plan ← IO.ofExcept (fixture left right)
  stage root "moved" plan plan .moved
  -- Equal width, same lowered program. Even the alias must lose the evidence.
  let edited ← IO.ofExcept (fixture (left.replace "🌱 L" "🌱 X") right)
  stage root "edited" edited plan .edited
  stage root "swapped" (← IO.ofExcept (fixture right left)) plan .swapped
  stage root "redirected" (← IO.ofExcept (fixture left right "y")) plan .redirected
