module

import Operations.OfferTreeFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations BatchSelection OfferTree

-- Each row fixes both decisions. For these inputs the two possible winning
-- programs and all their requests are determined by the explicit tag below.
private structure Expected where
  table : String
  key : String
  plainRank : Strength
  oldKept : Bool
  commonKept : Bool

private def cases : List Expected := [
  ⟨"7", "11", .allOutcomes, false, false⟩,
  ⟨"new WeakMap([])", "{id:7}", .upToStop, true, true⟩,
  ⟨"Object.defineProperty", "true", .allOutcomes, false, true⟩,
  ⟨"1", "Object.defineProperty", .allOutcomes, false, true⟩,
  ⟨"Math.PI / 2", "true", .allOutcomes, false, true⟩,
  ⟨"7", "[11]", .allOutcomes, false, true⟩,
  ⟨"7", "{id:11}", .allOutcomes, false, true⟩,
  ⟨"[7]", "11", .allOutcomes, false, true⟩,
  ⟨"Math.PI", "11", .allOutcomes, false, true⟩,
  ⟨"new WeakMap([])", "11", .upToStop, true, true⟩]

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

private def shape (label : String) (kept : Bool) (q : Program) (link : CheckedLink q World.probe []) : IO Unit := do
  let ids := (unitsOf link.linked).map (·.id)
  require (ids == (if kept then [0,1,2,3] else [1,0,2,3])) s!"{label}: winning rows {ids}"
  let entry := if kept then ["table.mjs","key.mjs","alias.mjs"] else ["key.mjs","alias.mjs"]
  for (moduleName, expected) in [("entry.mjs",entry), ("alias.mjs",["table.mjs"]), ("table.mjs",[]), ("key.mjs",[])] do
    let some m := q.find moduleName | throw (IO.userError s!"missing {moduleName}")
    let actual := m.imports.map (·.source)
    require (actual == expected) s!"{label}: {moduleName} expected {expected}, got {actual}"

private def check (e : Expected) : IO Unit := do
  let (s, b) ← Fixture.lastUse e.table e.key
  let label := s!"table={e.table}, key={e.key}"
  let tree := build s b
  let .ready p kept := tree | throw (IO.userError s!"{label}: no plain plan")
  require (s.promises == [.ecmascript] && p.effective.get == some [.ecmascript]) s!"{label}: plain promises"
  let oldTrace := original tree
  let .checked plain retry := oldTrace | throw (IO.userError s!"{label}: original planning failed")
  let .ok plainState := plain.result | throw (IO.userError s!"{label}: original plain refused")
  require (plainState.layout.strength == e.plainRank) s!"{label}: original plain rank"
  match retry, e.oldKept with
  | .full, false => pure ()
  | .checked k, true =>
    let .ok next := k.result | throw (IO.userError s!"{label}: original retry refused")
    require (next.layout.strength == .allOutcomes) s!"{label}: original retry rank"
  | _, _ => throw (IO.userError s!"{label}: original retry path")
  let .ok (flag, old) := oldTrace.result | throw (IO.userError s!"{label}: original failed")
  require (flag == e.oldKept && old.layout.strength == .allOutcomes) s!"{label}: original winner"
  let link ← IO.ofExcept old.layout.link
  shape label e.oldKept old.layout.installed link
  match p.alternative.get, e.commonKept with
  | .ok w, false => require (!w.flag) s!"{label}: common plain origin"
  | .error why, true => require (why.reason == "conflicting schedule") s!"{label}: {why.reason}"
  | _, _ => throw (IO.userError s!"{label}: common plain verdict")
  let d := alternative tree
  require (d.path == (if e.commonKept then .offered else .full)) s!"{label}: common reach"
  if e.commonKept || e.oldKept then
    let .offered k := kept.get | throw (IO.userError s!"{label}: absent retry")
    require (k.effective.get == some [.ecmascript]) s!"{label}: retained promises"
  let .ok w := d.result | throw (IO.userError s!"{label}: common failed")
  require (w.flag == e.commonKept) s!"{label}: common winner"
  have _strength := (w.cert.motion.exactLayout s.promises).allOutcomes
  have _checked := PairedComparison.certify_motion w.certified
  have _placement := GraphState.observeBeforeMotion_placement w.seen
  have _parts := GraphState.observeBeforeMotion_parts w.seen
  shape label e.commonKept w.a.candidate w.a.pair.after

public def main : IO Unit := cases.forM check
