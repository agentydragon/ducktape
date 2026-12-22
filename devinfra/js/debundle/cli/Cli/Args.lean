module

public import Checker.FreshGlobal

public section

open Debundle.Checker

namespace Debundle.Cli

/-- Validated authored-spec options. -/
structure ResolvedArgs where
  config : String
  modulesRoot : String
  modulesManifest : Option System.FilePath := none
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the entry. -/
  chunks : Array String := #[]

/-- Raw command-line options before the input mode has been validated. -/
structure RawResolvedArgs where
  specConfig : Option String := none
  modulesRoot : Option String := none
  modulesManifest : Option System.FilePath := none
  chunks : Array String := #[]

def ResolvedArgs.validate (raw : RawResolvedArgs) : Except String ResolvedArgs := do
  let some config := raw.specConfig | throw "expected --spec-config"
  let some modulesRoot := raw.modulesRoot | throw "--spec-config requires --modules-root"
  pure {
    config
    modulesRoot
    modulesManifest := raw.modulesManifest
    chunks := raw.chunks
  }

partial def resolvedArgs (acc : RawResolvedArgs) : List String → Except String (RawResolvedArgs × List String)
  | "--sequential" :: _ | "--exclude" :: _ => throw "authored specs require one complete batch; edit the spec instead"
  | "--spec-config" :: file :: rest => do
    if acc.specConfig.isSome then throw "--spec-config can be specified only once"
    resolvedArgs { acc with specConfig := some file } rest
  | "--modules-root" :: dir :: rest => do
    if acc.modulesRoot.isSome then throw "--modules-root can be specified only once"
    resolvedArgs { acc with modulesRoot := some dir } rest
  | "--modules-manifest" :: file :: rest => do
    if acc.modulesManifest.isSome then throw "--modules-manifest can be specified only once"
    resolvedArgs { acc with modulesManifest := some file } rest
  | "--chunk" :: id :: rest => resolvedArgs { acc with chunks := acc.chunks.push id } rest
  | rest => pure (acc, rest)

def usage : String :=
  "usage: debundle [FLAGS] SOURCE.js OPERATION.json OUT, or debundle [FLAGS] " ++
    "--spec-config CONFIG.yaml --modules-root DIR [--modules-manifest FILE.json] (--chunk ID=MODULE)+ ENTRY.js OUT"

structure Flags where
  frameMap : Bool := false
  reportExchanges : Bool := false
  renames : Option Bool := none
  emptyMap : Bool := false
  maxImportDepth : Option Nat := none

partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--frame-map" :: rest => flags { acc with frameMap := true } rest
  | "--report-exchanges" :: rest => flags { acc with reportExchanges := true } rest
  | "--browser-empty-import-map" :: rest => flags { acc with emptyMap := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--max-import-depth" :: n :: rest => do
    let some limit := n.toNat? | throw s!"expected --max-import-depth N, got {n}"
    flags { acc with maxImportDepth := some limit } rest
  | arg :: rest =>
    if arg.startsWith "--" && arg != "--spec-config" then throw s!"unsupported option {arg}"
    else pure (acc, arg :: rest)
  | [] => pure (acc, [])

end Debundle.Cli
end
