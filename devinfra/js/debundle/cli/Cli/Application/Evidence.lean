module

public import Cli.Reporting.Guarantee
public import Checker.Graph.Trace
public import Checker.Graph
public import Checker.Move

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open CoreJS.LinkedBehavior (Strength)

namespace Debundle.Cli

/-- Record a refused operation in `refusal` before failing. -/
def ofLog (refusal : IO.Ref (Option LogRefusal)) : Except LogRefusal α → IO α
  | .ok value => pure value
  | .error refused => do
    refusal.set (some refused)
    throw (IO.userError (toString refused))

structure ReportSink where
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none

private def proofEvidence {ps p q} : MoveProof ps p q → String
  | .ordered _ => "ordered-links"
  | .certified _ | .behavioral (.machine _) | .behavioral (.conditional ..) => "checkpoint-family"
  | .initial _ => "identity"
  | .behavioral (.observation ..) => "observation"

private def proofRoute {ps p q} : MoveProof ps p q → String
  | .ordered _ => "ordered"
  | .certified _ => "machine"
  | .behavioral (.machine _) => "exchange-machine"
  | .behavioral (.conditional ..) => "conditional-exchange"
  | .behavioral (.observation ..) => "exchange-script"
  | .initial _ => "initial"

def _root_.Debundle.Checker.GraphState.report (state : GraphState) (sink : ReportSink) : IO Unit := do
  sink.report.set (some {
    strength := state.layout.strength
    route := proofRoute state.layout.proof
    evidence := proofEvidence state.layout.proof
    entry := state.installed.entry
    allOutcomesFailure := state.layout.allOutcomesFailure.map Thunk.get })

end Debundle.Cli
end
