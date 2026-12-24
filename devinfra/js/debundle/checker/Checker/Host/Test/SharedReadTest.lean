module

import Checker.Host.Crossing

open CoreJS CoreJS.Machine Debundle.Checker CoreJS.LinkedBehavior.JobObservation

/-! The source, the destination and the counter have their own regions.
The alias uses another spelling for the source. -/

private def src : Addr := ⟨1, 0⟩
private def dest : Addr := ⟨2, 0⟩
private def counter : Addr := ⟨3, 0⟩
private def keep : Addr := ⟨3, 1⟩

private def env : Env :=
  { vars := [("source", src), ("hidden", src), ("copy", dest), ("counter", counter), ("keep", keep)], this := .undef }

private def fn (body : List Stmt) : Expr := .func (.mk (.fixed "") .normal false [] body)
private def write (x : Name) : Expr := .call (fn [.expr (.assign (.var x) (.num 9))]) []

/-- Install `keep`, then inspect the crossing from that state. -/
private def start (callee : Expr) (kind : DeclKind) (source : Option Val) : IO (State World.probe) := do
  let blank : Binding := if kind matches .var then ⟨some .undef, true⟩ else ⟨none, false⟩
  let s := { initialState World.probe 3 [] with
    region := 3, cells := #[#[], #[⟨source, true⟩], #[blank], #[⟨some (.num 0), true⟩, ⟨none, true⟩]] }
  let .ok (.val f) made := Machine.run 64 (.expr env callee, []) s | throw (IO.userError "missing callee")
  let .ok () ready := initVar env "keep" f made | throw (IO.userError "callee not installed")
  return { ready with region := 0 }

private def alias (kind : DeclKind) : LinkedUnit := (1, .decl kind "copy" (.var "hidden"), env)
private def call (args : List Expr) : LinkedUnit := (2, .expr (.call (.var "keep") args), env)

/-- The thrown value and the cells an observer can still reach, if the run
finished. The destination is only observable on a normal exit. -/
private def outcome (units : List LinkedUnit) (fuel : Nat) (s : State World.probe) :
    Option (Option Val × List (Option Binding)) :=
  match Machine.runUnits fuel units s with
  | .ok () t => some (none, [t.cellAt dest, t.cellAt counter])
  | .throw v t => some (some v, [t.cellAt counter])
  | _ => none

private def accepts (name : String) (args : List Expr) (callee := fn []) : IO Unit := do
  for kind in [DeclKind.var, .let_, .const] do
    let s ← start callee kind (some (.str "old"))
    let some law := HostRotation.acrossSharedReads? [] s [call args] (alias kind)
      | throw (IO.userError s!"refused {name}")
    for fuel in [max 2 law.ticks : 129] do
      let late := outcome [call args, alias kind] fuel s
      unless late == outcome [alias kind, call args] fuel s do
        throw (IO.userError s!"{name}: orders differ at {fuel}")
    if (outcome [call args, alias kind] 128 s).isNone then throw (IO.userError s!"{name} did not finish")

/-- Each refusal is a real difference between the two orders. -/
private def refuses (name : String) (args : List Expr) (callee := fn []) (source := some (Val.str "old")) : IO Unit := do
  let s ← start callee .const source
  if (HostRotation.acrossSharedReads? [] s [call args] (alias .const)).isSome then
    throw (IO.userError s!"accepted {name}")
  if outcome [call args, alias .const] 128 s == outcome [alias .const, call args] 128 s then
    throw (IO.userError s!"{name} does not distinguish the orders")

public def main : IO Unit := do
  let stop := Expr.call (fn [.expr (.assign (.var "counter") (.num 9)), .throw (.str "stop")]) []
  accepts "the first operand" [.var "source", write "counter"]
  accepts "a read after an independent effect" [write "counter", .var "source"]
  accepts "a read nested in an operand" [.num 1, .arr [.cond (.var "source") (.var "hidden") (.num 0)]]
  accepts "a throw before the read" [stop, .var "source"]
  accepts "a throw after the read" [.var "source", stop]
  accepts "a spread array of the source" [.spreadArg (.arr [.var "source"])]
  refuses "a write before the read" [write "source", .var "source"]
  refuses "a write through another spelling" [.var "source", write "hidden"]
  refuses "a direct assignment operand" [.assign (.var "source") (.num 9), .var "source"]
  refuses "a callee that captured the source" [.var "source"] (fn [.expr (.assign (.var "source") (.num 9))])
  refuses "an uninitialized source the call does not read" [write "counter"] (source := none)
