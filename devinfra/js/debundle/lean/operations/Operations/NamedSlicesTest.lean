module

import Operations.NamedSlices
import NativeJs.Input
import Hash.Sha256.Fast
import Hash.Sha256.Hex

open EsmSplit EsmSplit.Approaches.Operations

private def owner (path binding : String) : SelectorCandidates.ModuleSpec :=
  { path, spec := { privateHelpers := true, members := #[{ name := none, binding := { name := binding } }] } }

private def plan (source : String) (mods : Array SelectorCandidates.ModuleSpec) (enabled : List String)
    (mode : AuthoredSpec.UnassignedMode := .inlineInEntry) : Except String (List NamedSlices.Slice) := do
  let parsed ← NativeJs.resolveSource source
  let files ← ({} : GraphInput).push (← GraphModule.fromAST "entry.mjs" parsed.program)
  let spec : SelectorCandidates.ChunkProgram := {
    chunk := "main", program := parsed.program, modules := mods, mode
    importOrder := mods.map (·.path) ++ mode.catchall.toArray
    sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.toUTF8)) }
  let origin ← SelectorResolution.certifyWithOrigins files "entry.mjs" spec
  let slices ← NamedSlices.propose origin enabled
  discard <| NamedSlices.check origin enabled slices
  return slices

public def main : IO Unit := do
  let a := owner "a" "f"
  let b := owner "b" "g"
  let src := "function h(){return 1} function k(){return 2} export function f(){return h()} export function g(){return k()}"
  let both ← IO.ofExcept (plan src #[a,b] ["b","a"])
  unless both == [⟨"a","a-part-0",[0]⟩, ⟨"b","b-part-1",[1]⟩, ⟨"a","a",[2]⟩, ⟨"b","b",[3]⟩] do
    throw (IO.userError s!"wrong physical inventory: {repr both}")
  let explicitH := { a with spec := { a.spec with members := a.spec.members ++ (owner "a" "h").spec.members } }
  let .error anchor := plan src #[explicitH,b] ["a"] | throw (IO.userError "split an explicit helper")
  unless anchor.contains "canonical run" do throw (IO.userError anchor)
  let .error conflict := plan src #[a,{ b with path := "a-part-0" }] ["a"] | throw (IO.userError "aliased two files")
  unless conflict.contains "ambiguous physical slice" do throw (IO.userError conflict)
  -- A retained entry row breaks a run; a bare export between owned units does not.
  let mixed := "function h(){return 1} export {f}; function f(){return h()} 7; function k(){return f()}"
  let one ← IO.ofExcept (plan mixed #[a] ["a"] (.catchallIntervals "rest"))
  unless one == [⟨"a","a",[0,2]⟩, ⟨"rest","rest",[3,4]⟩] do
    throw (IO.userError s!"non-executable row split a named owner: {repr one}")
  let gap := "function h(){return 1} 7; export function f(){return h()} 8;"
  let inlineRows ← IO.ofExcept (plan gap #[a] ["a"])
  unless inlineRows == [⟨"a","a-part-0",[0]⟩, ⟨"a","a",[2]⟩] do throw (IO.userError "lost inline boundary")
  let residual ← IO.ofExcept (plan gap #[a] ["a"] (.catchallIntervals "rest"))
  unless residual == [⟨"a","a-part-0",[0]⟩, ⟨"rest","rest",[1]⟩, ⟨"a","a",[2]⟩, ⟨"rest","rest-part-3",[3]⟩] do
    throw (IO.userError s!"lost residual interval: {repr residual}")
