module

import Checker.PresentedCall
import Checker.Source.Presentation
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open Debundle.Request

open EsmSplit Debundle.Checker ModuleFiles CoreJS CallableReceiver SourcePresentation

private def plan (tag : String) (rename : Bool) : Except String Plan := do
  let source := "const seed = 7; function read() { /* 🌱 " ++ tag ++ " */ return seed + \"seed\"; } " ++
    "export { read as value }; export function other() { return 7; }"
  let move := Operation.move ⟨"entry.mjs", "reader.mjs", [0, 1], .exact []⟩
  let ops := if rename then [move, .rename ⟨"reader.mjs", "seed", "initial"⟩,
    .rename ⟨"reader.mjs", "read", "fetchValue"⟩] else [move]
  prepare [("entry.mjs", source)] "entry.mjs" ops

private def liveRead {p tree} {r : Replay p tree 200} (view : View r .final "value")
    (other : Addr) (rename : Bool) : IO Unit := do
  let source ← IO.ofExcept (StartupPresentation.prepare p tree view.key)
  let s := r.staged.state
  let fn := Val.obj view.addr
  let method := Val.obj functionToString
  let machine := StartupPresentation.dispatchWith (W := World.probe) Machine.call (some source)
  let live := machine 20 method
  let staged := SourcePresentation.dispatch view 20 method
  let .ok (.str label, .str text) _ := source.reflect 0 view.cell s
    | throw (IO.userError "could not reflect the live export")
  unless label.toString? == some (if rename then "fetchValue" else "read") && text.toString? == some view.text do
    throw (IO.userError "reflection used a different spelling")
  -- An argument cannot select a sibling. Ordinary calls still receive their own budget.
  for call in [live, staged] do
    let .ok (.str actual) _ := call fn [.obj other] s | throw (IO.userError "argument redirected the site")
    unless actual == text do throw (IO.userError "wrong live text")
  let .ok (.num 7) _ := machine 20 (.obj other) fn [] s | throw (IO.userError "lost ordinary call")
  let .fuel := machine 0 method fn [] s | throw (IO.userError "intrinsic ignored zero fuel")
  let .unknown (.model "non-object startup receiver") _ := live .undef [] s
    | throw (IO.userError "accepted a primitive receiver")
  let .unknown (.model "unverified startup receiver") _ := live (.obj other) [] s
    | throw (IO.userError "sibling borrowed text")

  -- The live read depends on the selected closure. Replay additionally
  -- requires the entire staged heap, even for an unrelated mutation.
  let .ok () changed := modifyObj other (fun o => { o with code := none }) s
    | throw (IO.userError "failed to change sibling")
  let .ok (.str after) _ := live fn [] changed | throw (IO.userError "sibling invalidated live read")
  unless after == text do throw (IO.userError "sibling changed source text")
  let .unknown (.model "different presentation state") _ := staged fn [] changed
    | throw (IO.userError "replay lost its full-state check")

  let some sibling := s.objAt other | throw (IO.userError "missing sibling")
  let .ok () replaced := modifyObj view.addr (fun _ => sibling) s
    | throw (IO.userError "failed to change the origin")
  unless keyAt? replaced view.addr != some view.key do throw (IO.userError "sibling kept the original site")
  let .ok () methodChanged := modifyObj functionToString (fun o =>
      { o with code := some (.host IntrinsicName.functionCall) }) s
    | throw (IO.userError "failed to change method")
  let .ok () proxy := modifyObj functionToString (fun o => { o with kind := .proxy ⟨other, view.addr, true⟩ }) s
    | throw (IO.userError "failed to proxy method")
  let invalid := [replaced, methodChanged, proxy] ++ (if rename then [{ s with display := [] }] else [])
  for bad in invalid do
    let .unknown (.model "unverified startup receiver") _ := live fn [] bad
      | throw (IO.userError "live call accepted stale evidence")
    let .unknown (.model "unverified presentation receiver") _ := staged fn [] bad
      | throw (IO.userError "replay missed the invalid receiver before comparing states")

private def exercise {p tree} (r : Replay p tree 200) (rename : Bool) : IO Unit := do
  let some v := SourcePresentation.check? r .final "value" | throw (IO.userError "missing presentation")
  let _proof := v.installed
  let original := "function read() { /* 🌱 A */ return seed + \"seed\"; }"
  let changed := "function fetchValue() { /* 🌱 A */ return initial + \"seed\"; }"
  unless v.text == (if rename then changed else original) do throw (IO.userError v.text)
  unless (SourcePresentation.check? r .unchanged "value").isSome == !rename &&
      (CallableReceiver.lookup? r "value").isSome == !rename do
    throw (IO.userError "equal-byte mode disagreed with the unchanged-source gate")
  let s := r.staged.state
  let some other := r.staged.address? "other" | throw (IO.userError "no sibling")
  liveRead v other rename
  let receiver := Val.obj v.addr
  let .ok method state := getProp (Machine.call 20) receiver (.str "toString") s
    | throw (IO.userError "intrinsic lookup failed")
  unless method == .obj functionToString do throw (IO.userError "wrong method")
  let invoke := SourcePresentation.dispatch v 20 method
  let .ok (.str text) _ := invoke receiver [] state | throw (IO.userError "dispatch stopped")
  unless text.toString? == some v.text do throw (IO.userError "wrong presentation")
  unless invoke (.obj other) [] state matches .unknown _ _ do throw (IO.userError "accepted sibling")
  -- A sibling cannot borrow the verified text, but can still be called normally.
  unless SourcePresentation.dispatch v 20 (.obj other) receiver [] state matches .ok (.num 7) _ do
    throw (IO.userError "ordinary sibling call did not return 7")
  unless SourcePresentation.dispatch v 0 method receiver [] state matches .fuel do
    throw (IO.userError "answered at zero fuel")
  let .ok (.str shown) _ := getProp (Machine.call 20) receiver (.str "name") s
    | throw (IO.userError "name lookup failed")
  unless shown.toString? == some (if rename then "fetchValue" else "read") do
    throw (IO.userError "stale function name")

private def stage (root : System.FilePath) (label : String) (rename tamper : Bool) : IO Unit := do
  let p ← IO.ofExcept (plan "A" rename)
  let author ← IO.ofExcept (plan (if tamper then "B" else "A") rename)
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let out := root / label
  let verdict ← certifyOutput (α := Unit) parts out (root / "work") fun tree => do
    let some replay := replay? p tree 200 | throw (IO.userError "failed to restore physical graph")
    if tamper then
      if (SourcePresentation.check? replay .final "value").isSome then
        throw (IO.userError "accepted a changed comment")
      return .error "presentation mismatch"
    exercise replay rename
    return .ok ()
  unless verdict.isOk == !tamper && (← out.pathExists) == !tamper do
    throw (IO.userError s!"{label}: unexpected publication {repr verdict}")

public def main : IO Unit := IO.FS.withTempDir fun root => do
  stage root "equal" false false
  stage root "respelled" true false
  stage root "tampered" true true
