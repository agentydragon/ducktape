module

import Operations.Machine.Source.Prefix

open CoreJS EsmSplit.Approaches.Operations SourceCallFrame

private def fixture (writer : Bool) := Program.single [
  .funDecl (.mk (.fixed "keep") .normal false ["v"] [.ret (.var "v")]),
  .funDecl (.mk (.fixed "touch") .normal false ["v"] [.ret (.assign (.member (.var "v") (.str "note")) (.num 1))]),
  .decl .const "reader" (.func (.mk (.fixed "") .normal false [] [.ret (.num 11)])),
  .decl .const "alias" (.var "reader"),
  .decl .const "saved" (.call (.var (if writer then "touch" else "keep")) [.var "alias"]),
  .decl .const "number" (.call (.var "keep") [.num 7]),
  .decl .const "copy" (.var "saved")]

private def exercise (writer : Bool) : IO Unit := do
  let p := fixture writer
  let .ok modules ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let [keep, touch, reader, alias, call, number, copy] := unitsOf modules | throw (IO.userError "wrong schedule")
  let .ok () start := Machine.runUnits 100 [keep, touch, reader] ready | throw (IO.userError "missing reader")
  let some slot := reader.env.vars.lookup "reader" | throw (IO.userError "missing cell")
  let .ok (.obj a) _ := readCell slot start | throw (IO.userError "missing closure")
  let rows := [slot.region, a.region, functionToString.region]
  let pre := [alias, call, number, copy]
  let .ok () done := Machine.runUnits 100 pre start | throw (IO.userError "helper prefix did not return")
  if writer then
    let .ok (.num 1) _ := getProp (Machine.call 10) (.obj a) (.str "note") done
      | throw (IO.userError "writer missed the reader")
    if (machinePrefix? rows 85 start pre).isSome then throw (IO.userError "accepted a successful write")
  else
    let .fuel := Machine.runUnits 16 pre start | throw (IO.userError "helper returned a tick early")
    if (machinePrefix? rows 1 start pre).isSome || (machinePrefix? rows 85 start [call]).isSome then
      throw (IO.userError "accepted exhaustion or an uninitialized argument")
    for n in [2, 85] do
      let some ⟨t, _, kept⟩ := machinePrefix? rows n start pre | throw (IO.userError "lost the reader")
      have _atSlot := kept.cell slot (by simp [rows])
      let .ok (.obj saved) _ := readVar copy.env "copy" t | throw (IO.userError "lost helper result")
      let .ok (.num 7) _ := readVar number.env "number" t | throw (IO.userError "wrong numeric argument")
      unless saved == a && (StateMatch.probe t done).isSome do throw (IO.userError "wrong successor")
    let .ok () before := Machine.runUnits 100 [alias] start | throw (IO.userError "alias stopped")
    let redirected := {call.env with vars := ("saved", slot) :: call.env.vars}
    if (machineStep? rows 85 before (call.id, call.stmt, redirected)).isSome ||
        (machineStep? ((call.id + 1) :: rows) 85 before call).isSome then
      throw (IO.userError "accepted a protected destination or activation")

public def main : IO Unit := do
  exercise false
  exercise true
