module

public import EsmSplit.CoreJS.Runtime
public import Lean.Data.Json.FromToJson

@[expose] public section

namespace CoreJS.WindowPerformance

/-- One Window's monotonic clock and origin, supplied by a deployment replay. -/
structure Samples where
  now : Array Float
  timeOrigin : Float
  navigationStart : Float
  deriving Lean.FromJson

def Samples.parse (json : Lean.Json) : Except String Samples := do
  let data : Samples ← Lean.fromJson? json
  unless (data.now.push data.timeOrigin |>.push data.navigationStart).all
      (fun n => !n.isNaN && !n.isInf && n >= 0) do
    throw "expected finite nonnegative performance timestamps"
  return data

def ref (samples : Option Samples) (owner key : String) : Option HostValue := do
  guard (samples.isSome && owner == "performance" && key == "timing")
  return .identity "performance.timing"

def read (samples : Option Samples) (owner key : String) : Option WVal := do
  let data ← samples
  match owner, key with
  | "performance", "timeOrigin" => return .prim (.num data.timeOrigin)
  | "performance.timing", "navigationStart" => return .prim (.num data.navigationStart)
  | _, _ => none

def now (samples : Option Samples) (consumed : Nat) : Option Float :=
  samples.bind fun data => data.now[consumed]?

end CoreJS.WindowPerformance

end
