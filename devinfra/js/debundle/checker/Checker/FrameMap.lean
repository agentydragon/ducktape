module

public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.ModuleFiles
public import NativeJs.ConstructorSites
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex

public section

open EsmSplit

namespace Debundle.Checker.FrameMap
open Lean (Json)
open EsmSplit.ModuleFiles (OutputPart Readback)
open CoreJS.LinkedInput (OriginalUnits)

private def groupSites (sites : Except String (Array NativeJs.ConstructorSite)) :
    Except String (Std.HashMap Nat (Array NativeJs.ConstructorSite)) := do
  let mut groups := {}
  for site in ← sites do
    groups := groups.insert site.unit ((groups.getD site.unit #[]).push site)
  return groups

private def frame (path : String) (site : NativeJs.ConstructorSite) (name : Option String) : Json :=
  Json.mkObj ([("module", .str path), ("lineno", Lean.toJson site.line), ("colno", Lean.toJson site.column)] ++
    name.toList.map fun n => ("function", .str n))

-- Only a leaf declaration supplies name evidence. A constructor in a nested
-- callable can report the same spelling as its enclosing declaration.
private partial def containsCallable (n : ESTree.Node) : Bool :=
  match n with
  | .expr (.function_ _) | .expr (.arrow _) | .expr (.class_ _) |
    .stmt (.declaration (.function_ _)) | .stmt (.declaration (.class_ _)) => true
  | _ => n.children.any containsCallable

private def declarationName (node : ESTree.TopLevel) : Option String := do
  let f ← match node.item with
    | .statement (.declaration (.function_ f)) | .exportNamed { declaration := some (.function_ f), .. } => some f
    | _ => none
  if (ESTree.Node.stmt (.declaration (.function_ f))).children.any containsCallable then none
  else return (← f.id).name

private def digest (source : String) : Json :=
  .str (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8))

/-- Construct rows from the checker's executable ordinals, not names or line deltas.
Both constructor inventories are read from physical text. The restored ordered
syntax must agree before lexical occurrences can be paired. -/
def build (parts : List OutputPart) (original : OriginalUnits) (pinned : List String)
    (program : CoreJS.Program) (readback : Readback) (restored : ESTree.Files) (staticResolve := false) : IO Json := do
  let mut byPath : Std.HashMap String (Array Nat) := {}
  for (name, global) in original.paths.zipIdx do
    byPath := byPath.insert name ((byPath.getD name #[]).push global)
  let mut rows := #[]
  let mut sources := #[]
  let mut outputs := #[]
  for part in parts do
    if part.verbatim then continue
    let [source] := part.programs.keys.filter pinned.contains |
      throw (IO.userError "expected one original module per changed part")
    let sourceSiteArray := match part.constructorOffsets with
      | some offsets => NativeJs.constructorSitesFromOffsets part.source part.sourceNodes offsets
      | none => NativeJs.constructorSites part.source
    let sourceSites ← IO.ofExcept (groupSites sourceSiteArray)
    let mut byId : Std.HashMap Nat (Array NativeJs.ConstructorSite) := {}
    for (localUnit, sites) in sourceSites do
      let some id := (byPath.getD source #[])[localUnit]? | throw (IO.userError "missing original unit")
      byId := byId.insert id sites
    sources := sources.push (source, digest part.source)
    for name in part.programs.keys do
      let some physical := readback.files.get? name | throw (IO.userError s!"missing {name}")
      let text ← match physical.sourceText with
        | some text => pure text
        | none => IO.FS.readFile (readback.directory / name)
      outputs := outputs.push (name, digest text)
      let physicalUnits ← IO.ofExcept (ESTreeUnits.nodes physical)
      let siteArray := match readback.constructorOffsets.get? name with
        | some offsets => NativeJs.constructorSitesFromOffsets text physicalUnits offsets
        | none => NativeJs.constructorSites text
      let sites ← IO.ofExcept (groupSites siteArray)
      let some logical := restored.get? name | throw (IO.userError s!"missing restored {name}")
      let some m := program.find name | throw (IO.userError s!"missing placement for {name}")
      let logical ← IO.ofExcept (ESTreeUnits.nodes logical)
      let slots := CoreJS.LinkedInput.executableSlots logical
      unless slots.size == m.body.length do throw (IO.userError s!"{name}: wrong executable slot count")
      for (slot, (id, _)) in slots.toList.zip m.body do
        let emittedSites := sites.getD slot #[]
        let toSites := byId.getD id #[]
        if emittedSites.isEmpty && toSites.isEmpty then continue
        let (some orig, some emit, some reread) := (original.nodes[id]?, logical[slot]?, physicalUnits[slot]?) |
          throw (IO.userError s!"{name}: missing constructor unit {id}")
        let some origin := original.paths[id]? |
          throw (IO.userError s!"{name}: missing original constructor unit path {id}")
        unless emittedSites.size == toSites.size &&
            CoreJS.LinkedInput.sameSiteSyntax orig.item emit.item origin name staticResolve do
          throw (IO.userError s!"{name}: cannot pair constructor occurrences in original unit {id}")
        let fromName := declarationName reread
        let toName := declarationName orig
        for (a, b) in emittedSites.zip toSites do
          rows := rows.push <| Json.mkObj [
            ("from", frame name a fromName), ("to", frame source b toName)]
  return Json.mkObj [("sources", Json.mkObj sources.toList), ("outputs", Json.mkObj outputs.toList), ("sites", .arr rows)]

end Debundle.Checker.FrameMap
