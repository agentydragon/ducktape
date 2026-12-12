module

import EsmSplit.CoreJS.ImportExecution

public section

open CoreJS CoreJS.ImportExecution CoreJS.ImportSurface

private def recording : World where
  σ := List String
  init := []
  step := fun name receiver args log =>
    match name, receiver, args with
    | "import()", .undef, [.str path] =>
      (.ret (.bool false), log ++ [path.toString?.getD "<invalid>"])
    | _, _, _ => (.unknown "unexpected request", log)
  talk := fun _ log => (.unknown "unexpected host conversation", log)

private def initial : State recording where
  region := 0
  heap := #[#[]]
  cells := #[#[]]
  out := #[]
  display := []
  world := ⟨["preceding effect"], #[]⟩

private def start (file : File) : IO (List String) := do
  let target ← IO.ofExcept (targetAt file 0 0 0)
  let call : Call recording := fun _ _ _ => unknown "unexpected call"
  let .ok (.obj addr) final := prim call (.dynamicImport target) [] initial
    | throw (IO.userError "load did not start")
  unless addr == ⟨0, 0⟩ && final.heap[0]?.any (fun objs => objs.size == 1 &&
      objs[0]?.any (fun o => o.promise == some .pending)) do
    throw (IO.userError "load did not return the fresh pending promise")
  return final.world.state

def main : IO Unit := do
  let original : File := ⟨"main.js", "const f = () => import('./locale.js');"⟩
  let moved : File := ⟨"src/ui.js", "const f = () => import(\"../locale.js\");"⟩
  let changed : File := ⟨"src/ui.js", "const f = () => import(\"../other.js\");"⟩
  let before ← IO.ofExcept (index original)
  let after ← IO.ofExcept (index moved)
  let wrong ← IO.ofExcept (index changed)
  let _ ← IO.ofExcept (check before 0 after 0)
  if (check before 0 wrong 0).isOk then throw (IO.userError "accepted a retargeted request")
  let actual ← start original
  unless actual == ["preceding effect", "locale.js"] && (← start moved) == actual &&
      (← start changed) == ["preceding effect", "other.js"] do
    throw (IO.userError "the host observed an incorrect import trace")
