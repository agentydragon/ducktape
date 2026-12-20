module

import Operations.PublicIdentity
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations.PublicIdentity

private abbrev S := State World.probe

private def program (reverse := false) (target := "live") : Program :=
  let callback := Expr.func (.mk (.fixed "") .normal false ["next"]
    [.expr (.assign (.var "live") (.var "next")), .ret (.var "live")])
  let body : List Stmt := [
    .decl .let_ "live" (.num 0),
    .decl .let_ "other" (.num 0),
    .decl .let_ "receive" callback,
    .decl .let_ "decoy" callback,
    .decl .let_ "joined" (.var "receive"),
    .decl .const "registered" (.bool true)]
  let names := [("current", target), ("send", "receive"), ("alias", "receive"),
    ("joined", "joined"), ("distinct", "decoy"), ("registered", "registered")]
  { entry := "entry", modules := [
    { name := "entry", imports := [], body := (List.range body.length).zip body,
      exports := if reverse then names.reverse else names }] }

private def lookup {p : Program} (link : CheckedLink p World.probe []) (name : Name) : IO Addr := do
  let names ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some a := names.lookup name | throw (IO.userError s!"missing {name}")
  return a

private def object (s : S) (a : Addr) : IO Addr := do
  let .ok (.obj obj) _ := readCell a s | throw (IO.userError "not an object")
  return obj

private def invoke (s : S) (obj : Addr) : IO S := do
  let .ok (.num 7) after := Machine.call 512 (.obj obj) .undef [.num 7] s
    | throw (IO.userError "callback failed")
  return after

private def run {p : Program} (link : CheckedLink p World.probe []) : IO (Boundaries World.probe) := do
  let units := unitsOf link.linked
  let .ok () started := Machine.runUnits 512 (units.take 5) link.ready
    | throw (IO.userError "prefix failed")
  let callback ← object started (← lookup link "send")
  let .ok (.handle 0) registration := toW (.obj callback) started
    | throw (IO.userError "registration failed")
  let .ok () decision := Machine.runUnits 512 (units.drop 5) registration
    | throw (IO.userError "suffix failed")
  let .ok (.obj retained) _ := fromW (.handle 0) decision | throw (IO.userError "lost callback")
  return ⟨registration, decision, ← invoke decision retained⟩

def main : IO Unit := do
  let left ← IO.ofExcept (checkLink (program false))
  let right ← IO.ofExcept (checkLink (program true))
  let a ← run left
  let b ← run right
  let stages ← IO.ofExcept (checkThrough left right "send" "current" 0 a b)
  have _continuous := stages.continuity
  let checkPair := check left right "send" "current" 0
  let current ← lookup right "current"
  let send ← lookup right "send"
  let joined ← lookup right "joined"
  let callback ← object b.decision send
  let decoy ← object b.decision (← lookup right "distinct")
  unless send == (← lookup right "alias") && joined != send &&
      (← object b.decision joined) == callback && callback != decoy &&
      stages.first.current == .num 0 && stages.last.current == .num 7 do
    throw (IO.userError "wrong alias, object identity or live write")
  -- A write to the live export leaves the callback and canonical slot
  -- available for another delivery. Rebinding send instead breaks that link.
  have afterWrite := (stages.middle.installedWriter.write (.num 5)).2.2.2
  have _held := retained_held afterWrite.keeps
  let .ok () written := writeCell current (.num 5) b.decision | throw (IO.userError "live write failed")
  let .ok (.obj saved) _ := fromW (.handle 0) written | throw (IO.userError "lost saved callback")
  let .ok (.handle slot) _ := toW (.obj saved) written | throw (IO.userError "handoff failed")
  unless saved == callback && slot == 0 && (← object written send) == saved &&
      written.cellAt current == some ⟨some (.num 5), true⟩ &&
      (← invoke written saved).cellAt current == b.exit.cellAt current do
    throw (IO.userError "live write broke the registered callback")
  let .ok () rebound := writeCell send (.obj decoy) b.decision | throw (IO.userError "rebind failed")
  let .error "source handle does not retain exported callback" := checkPair rebound rebound
    | throw (IO.userError "accepted an export rebound away from its handle")
  let sameReturn ← invoke b.decision decoy
  unless sameReturn.cellAt current == b.exit.cellAt current do
    throw (IO.userError "decoy must produce the same observable scalar")
  let replaced := {b.exit with world := {b.exit.world with handed := #[decoy]}}
  if (checkPair a.exit replaced).isOk || (checkPair replaced replaced).isOk then
    throw (IO.userError "accepted decoy handle")
  if (checkPair a.exit (b.exit.assign joined (.obj decoy))).isOk then
    throw (IO.userError "split a joined identity")
  let substituted := replaced.assign send (.obj decoy)
  let _ ← IO.ofExcept (checkPair substituted substituted)
  if (checkThrough left right "send" "current" 0 {a with exit := substituted}
      {b with exit := substituted}).isOk then
    throw (IO.userError "lost the registered callback at exit")
  if (checkPair a.registration b.decision).isOk then
    throw (IO.userError "missed the TDZ of registered")
  let immutable := b.exit.cells.modify current.region
    (·.modify current.index fun binding => {binding with mutable := false})
  if (checkPair a.exit {b.exit with cells := immutable}).isOk then
    throw (IO.userError "accepted changed mutability")
  let retarget ← IO.ofExcept (checkLink (program true "other"))
  let c ← run retarget
  unless c.decision.cellAt (← lookup retarget "current") == a.decision.cellAt current do
    throw (IO.userError "retarget must have identical scalar and mutability")
  -- Both links now agree on the *wrong* export. The writer still closes
  -- over live, while the equal-valued exported cell is other.
  if (check retarget retarget "send" "current" 0 c.decision c.decision).isOk then
    throw (IO.userError "accepted callback capturing a private cell")
  if (check left retarget "send" "current" 0 a.decision c.decision).isOk then
    throw (IO.userError "accepted a different live cell with the same value")

end
