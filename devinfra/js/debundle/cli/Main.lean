module

public import Cli.Application.Run
import Cli.REPL

public section

open Debundle.Checker
open Lean (Json)
open SplitPlan.ModuleFiles

namespace Debundle.Cli

/-- Every proposal starts from the original linked graph for this invocation
and gets its own receipt, candidate link and proof. -/
def main (args : List String) : IO UInt32 := do
  try
    let (parsed, rest) ← IO.ofExcept (flags {} args)
    let options ← match parsed.hostFile with
      | none => pure parsed
      | some file => pure { parsed with host := ← AuthoredSpec.HostSpec.read file }
    match rest with
    | "--repl" :: tail =>
      try
        let [entry] := tail | throw (IO.userError "expected --repl ENTRY")
        runRepl options entry
      catch e =>
        IO.eprintln e.toString
        return 1
    | "--trial-only" :: spec => (← runCli options spec (.trial (← IO.mkRef none))).write
    | "--trial-batch" :: tail | "--selector-batch" :: tail =>
      let mode := rest.headD ""
      let [file, entry] := tail | throw (IO.userError s!"expected {mode} FILE ENTRY")
      let rows ← IO.ofExcept (← readJson file).getArr?
      if rows.isEmpty then throw (IO.userError "expected a nonempty array of trial arguments")
      let batch : AuthoredMode true ← if mode == "--selector-batch" then
        pure (.selectors (← IO.mkRef none))
      else pure (.trial (← IO.mkRef none))
      let mut refused := false
      for (row, index) in rows.zipIdx 1 do
        let started ← IO.monoNanosNow
        let result : TrialResult ← match Lean.fromJson? (α := List String) row with
        | .error why =>
          IO.eprintln (Json.mkObj [
            ("event", .str "finding"), ("kind", .str "refusal"),
            ("index", Lean.toJson index),
            ("claims", Json.mkObj [("reason", .str why)])]).compress
          (← IO.getStderr).flush
          pure (.reject why)
        | .ok spec => runCli options (spec ++ [entry]) batch (some index)
        IO.println result.toJson.compress
        if result matches .rejected .. then refused := true
        let elapsedMs := ((← IO.monoNanosNow) - started) / 1000000
        let event := Json.mkObj [
          ("event", .str "proposal"),
          ("index", Lean.toJson index),
          ("status", .str result.status),
          ("elapsedMs", Lean.toJson elapsedMs)]
        IO.eprintln event.compress
        (← IO.getStderr).flush
        (← IO.getStdout).flush
      return if refused then 1 else 0
    | _ => (← runCli options rest .publish).write
  catch e =>
    IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
    return 1

end Debundle.Cli

/-- Exit explicitly: a reference run given up after its budget may still be running. -/
def main (args : List String) : IO UInt32 := do
  let code ← Debundle.Cli.main args
  (← IO.getStdout).flush
  IO.Process.exit code.toUInt8
end
