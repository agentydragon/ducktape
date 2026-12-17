module

import EsmSplit.CoreJS.ConstantCallSwap
import EsmSplit.CoreJS.ExactProjectedSwap

open CoreJS CoreJS.LinkedBehavior

public def main : IO Unit := do
  let p := Program.single [
    .funDecl (.mk (.fixed "make") .normal false [] [.ret (.num 1)] none),
    .decl .const "alias" (.var "make"),
    .decl .const "result" (.call (.var "alias") []),
    .decl .const "marker" (.str "tag")]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "missing constant-call link")
  let [_, copy, call, tag] := unitsOf linked | throw (IO.userError "missing saved-call rows")
  let certify := fun row => ConstantCallSwap.certificate? ready [copy] row tag
  let some ⟨cert⟩ := certify call | throw (IO.userError "lost the saved call")
  have _audit := cert.runs World.probe [] 13
  let some mark := tag.env.vars.lookup "marker" | throw (IO.userError "missing marker destination")
  let redirected : LinkedUnit := (call.id, call.stmt, {call.env with vars := ("result", mark) :: call.env.vars})
  if (certify redirected).isSome then
    throw (IO.userError "accepted a saved call redirected into the marker cell")
  for reverse in [false, true] do
    let pair := fun u => if reverse then [copy, tag, u] else [copy, u, tag]
    let moved := fun u => if reverse then [copy, u, tag] else [copy, tag, u]
    let (a,b) := if reverse then (tag,call) else (call,tag)
    let selected := ExactProjectedSwap.checkExchangeWithAppend ready [copy] a b
      (fun _ => false) (fun _ => false) (fun _ => false) (fun _ => true)
    unless selected == some true do throw (IO.userError "constant-call evidence bypassed")
    let .ok (1, _) := ExactProjectedSwap.checkScheduleSteps ready (pair call) (moved call) (some [1])
      | throw (IO.userError "lost the prefixed constant-call swap")
    let .error why := ExactProjectedSwap.checkScheduleSteps ready (pair redirected) (moved redirected) (some [1,99])
      | throw (IO.userError "accepted a redirected call")
    let expected := if reverse then [tag.id, call.id] else [call.id, tag.id]
    unless why.units == expected do
      throw (IO.userError s!"lost the first refusal: {why.reason}")
