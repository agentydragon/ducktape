module

public import Checker.FreshGlobal
import EsmSplit.CoreJS.Modules.ModuleInput

public section

open Debundle.Checker

namespace Debundle.Cli

/-- Validated authored-spec options. -/
structure ResolvedArgs where
  config : String
  modulesRoot : String
  modulesManifest : Option System.FilePath := none
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the graph root. -/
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
  "usage: debundle [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "debundle [FLAGS] AST.json OPERATION.json, or debundle [FLAGS] [--renames=on|off] " ++
    "--spec-config CONFIG.yaml --modules-root DIR [--modules-manifest FILE.json] " ++
    "(--chunk ID=MODULE)+ ENTRY.js OUT; " ++
    "with --equivalence-only use --trial-only before --spec-config and omit OUT, " ++
    "or use --trial-batch FILE.json ENTRY.js (use --selector-batch to stop after selection); " ++
    "for interactive equivalence trials use --repl ENTRY.js; " ++
    "FLAGS are --placement-only, --equivalence-only, --frame-map, --lower-all, --keep-going, --host-promise ID (repeatable), --host-module SPECIFIER (repeatable), --base-url /PATH/, --graph-root DIR, --browser-empty-import-map, " ++
      "--static-import-meta-resolve (move import.meta.url reads out of modules that use import.meta only for " ++
      "direct, nonoptional reads of .url and .resolve. Requires --equivalence-only, a native synchronous resolver that " ++
      "always returns without side effects, and the same canonical static module URLs before and after without redirects, import maps, " ++
      "custom loaders, queries or fragments), " ++
      "--deployment FILE.json, --reference-fresh-global KEY, " ++
      "--reference-absent-global NAME, --reference-error-realm node|standard, --reference-string-compilation, " ++
      "--max-import-depth N and --reference-budget-ms N"

inductive PublicationGoal where
  | startup
  | preview
  | equivalence
  deriving BEq, DecidableEq

@[expose] def PublicationGoal.skipStartup : PublicationGoal → Bool
  | .startup => false
  | .preview | .equivalence => true

def PublicationGoal.label : PublicationGoal → String
  | .startup => "certified-startup"
  | .preview => "placement-only"
  | .equivalence => "equivalence-only"

/-- Leading flags. -/
structure Flags where
  goal : PublicationGoal := .startup
  frameMap : Bool := false
  standIns : Bool := true
  keepGoing : Bool := false
  /-- `--renames=on|off`, for authored selector inputs. -/
  renames : Option Bool := none
  host : CoreJS.HostPromises := {}
  deployment : Option System.FilePath := none
  freshGlobals : List String := []
  absentGlobals : List String := []
  errorRealm : Option CoreJS.ErrorRealmSnapshot := none
  allowCompilation : Bool := false
  /-- `--browser-empty-import-map`: require a native browser without effective import mappings. -/
  emptyMap : Bool := false
  /-- Allow direct import.meta.url reads to move under the static URL and native resolver contract. -/
  staticResolve : Bool := false
  -- TODO: `emptyMap`, `staticResolve`, `hostModules`, `baseUrl` and `graphRoot` each state one fact about the host that
  -- loads the modules. Design one description of that host before adding another (TODO.md § One description of the
  -- module host).
  /-- `--host-module SPECIFIER`: imports the host answers without a file of the graph (`Checker.discover`). -/
  hostModules : List String := []
  /-- `--base-url /PATH/`: the absolute URL path of the graph root (`Checker.discover`). -/
  baseUrl : Option String := none
  /-- `--graph-root DIR`: the directory module names are relative to, if not the entry's (`EntryFile.locate`). -/
  graphRoot : Option System.FilePath := none
  /-- `--max-import-depth N`: refuse to emit an output deeper than `N` nested modules. -/
  maxImportDepth : Option Nat := none
  /-- `--reference-budget-ms N`: the reference run's wall-clock budget (`ReferenceRun.bounded`). -/
  referenceBudgetMs : UInt32 := 20000

/-- Leading `--lower-all`, `--keep-going`, `--renames=on|off`, `--host-promise ID` (repeatable),
`--host-module SPECIFIER` (repeatable), `--base-url /PATH/`, `--graph-root DIR`,
`--browser-empty-import-map`, `--static-import-meta-resolve`, `--deployment FILE.json`, `--max-import-depth N` and
`--reference-budget-ms N`, in any order. -/
partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--equivalence-only" :: rest => do
    if acc.goal == .preview then throw "--equivalence-only conflicts with --placement-only"
    flags { acc with goal := .equivalence } rest
  | "--placement-only" :: rest => do
    if acc.goal == .equivalence then throw "--equivalence-only conflicts with --placement-only"
    flags { acc with goal := .preview } rest
  | "--frame-map" :: rest => flags { acc with frameMap := true } rest
  | "--lower-all" :: rest => flags { acc with standIns := false } rest
  | "--keep-going" :: rest => flags { acc with keepGoing := true } rest
  | "--browser-empty-import-map" :: rest => flags { acc with emptyMap := true } rest
  | "--static-import-meta-resolve" :: rest => flags { acc with staticResolve := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--host-promise" :: id :: rest => do
    flags { acc with host := ← acc.host.add (← CoreJS.HostPromise.ofId id) } rest
  | "--host-module" :: specifier :: rest => do
    if (CoreJS.ModuleInput.hostModule? specifier).isNone then throw s!"expected a bare or node: module specifier, got {specifier}"
    if acc.hostModules.contains specifier then throw s!"duplicate --host-module {specifier}"
    flags { acc with hostModules := acc.hostModules ++ [specifier] } rest
  | "--base-url" :: url :: rest => do
    unless url.startsWith "/" && url.endsWith "/" do throw s!"expected --base-url to start and end with /, got {url}"
    if acc.baseUrl.isSome then throw "--base-url can be specified only once"
    flags { acc with baseUrl := some url } rest
  | "--graph-root" :: dir :: rest => do
    if acc.graphRoot.isSome then throw "--graph-root can be specified only once"
    flags { acc with graphRoot := some dir } rest
  | "--reference-string-compilation" :: rest => do
    if acc.allowCompilation then throw "--reference-string-compilation can be specified only once"
    flags { acc with allowCompilation := true } rest
  | "--reference-absent-global" :: name :: rest => do
    unless FreshGlobal.optionalHost name do throw "expected an optional host global name"
    if acc.absentGlobals.contains name then throw "duplicate absent global name"
    flags { acc with absentGlobals := acc.absentGlobals ++ [name] } rest
  | "--reference-fresh-global" :: key :: rest => do
    unless FreshGlobal.eligible key do throw "expected a private fresh global name"
    if acc.freshGlobals.contains key then throw "duplicate fresh global name"
    flags { acc with freshGlobals := acc.freshGlobals ++ [key] } rest
  | "--reference-error-realm" :: name :: rest => do
    if acc.errorRealm.isSome then throw "--reference-error-realm can be specified only once"
    let snapshot ← match name with
      | "node" => pure CoreJS.ErrorRealmSnapshot.node
      | "standard" => pure CoreJS.ErrorRealmSnapshot.standard
      | _ => throw "expected --reference-error-realm node or standard"
    flags { acc with errorRealm := some snapshot } rest
  | "--deployment" :: file :: rest => do
    if acc.deployment.isSome then throw "--deployment can be specified only once"
    flags { acc with deployment := some file } rest
  | ["--deployment"] => throw "expected --deployment FILE.json"
  | "--max-import-depth" :: n :: rest => do
    let some limit := n.toNat? | throw s!"expected --max-import-depth N, got {n}"
    flags { acc with maxImportDepth := some limit } rest
  | "--reference-budget-ms" :: n :: rest => do
    let some ms := n.toNat? | throw s!"expected --reference-budget-ms N, got {n}"
    if h : ms < UInt32.size then
      flags { acc with referenceBudgetMs := UInt32.ofNatLT ms h } rest
    else
      throw s!"--reference-budget-ms exceeds {UInt32.size - 1}: {n}"
  | arg :: rest =>
    if arg.startsWith "--renames" then throw s!"expected --renames=on or --renames=off, got {arg}"
    else pure (acc, arg :: rest)
  | [] => pure (acc, [])

end Debundle.Cli

end
