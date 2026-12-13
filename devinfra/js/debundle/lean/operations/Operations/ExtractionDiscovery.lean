module

public import Operations.Resolved
public import EsmSplit.ESTreeSource
public import EsmSplit.ESTreeUnits
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex

public section

open Lean (Json)

namespace EsmSplit.Approaches.Operations.ExtractionDiscovery

/-- Probe contiguous ranges of residual units containing `seed`, within `[start, stop)`. -/
structure Request where
  chunk : String
  start : Nat
  stop : Nat
  seed : Nat
  target : String
  limit : Nat

def Request.parse (json : Json) : Except String Request := do
  let request : Request ← return {
    chunk := ← json.getObjValAs? String "chunk"
    start := ← json.getObjValAs? Nat "start"
    stop := ← json.getObjValAs? Nat "stop"
    seed := ← json.getObjValAs? Nat "seed"
    target := ← json.getObjValAs? String "target"
    limit := ← json.getObjValAs? Nat "limit" }
  unless request.start ≤ request.seed && request.seed < request.stop do
    throw "discovery seed must lie in the half-open range"
  if request.limit == 0 then throw "discovery limit must be positive"
  return request

private structure SourceSpan where
  start : Nat
  stop : Nat

/-- Split declarators have a shared statement range. Count the declarator only
in that case, leaving the statement keyword, separators and whitespace out. -/
private def unitSpan (nodes : Array ESTree.TopLevel) (unit : Nat) : Except String ESTree.Span := do
  let node := nodes[unit]!
  let sameSpan (other : Nat) := nodes[other]?.any (·.span == node.span)
  let shared := (unit > 0 && sameSpan (unit - 1)) || sameSpan (unit + 1)
  let span := if shared then (ESTreeUnits.declarators node)[0]?.bind (·.span) else node.span
  let some span := span | throw s!"unit {unit} has no source span"
  return span

private def byteSpan (text : ESTreeSource.Text) (nodes : Array ESTree.TopLevel) (unit : Nat) :
    Except String SourceSpan := do
  let span ← unitSpan nodes unit
  return ⟨(← text.bytePosition span.start).byteIdx, (← text.bytePosition span.stop).byteIdx⟩

private def operationJson (move : MoveOperation) (orders : List (String × List String)) : Json :=
  Json.mkObj [("op", .str "batch"), ("moves", .arr #[Json.mkObj [
    ("source", .str move.source), ("target", .str move.target), ("units", Lean.toJson move.units),
    ("importOrder", Lean.toJson move.importOrder.order)]]),
    ("imports", Json.mkObj (orders.map fun (name, order) => (name, Lean.toJson order)))]

private def candidate (state : GraphState) (existing : List String)
    (explain : Refusal → Except String Refusal) (request : MoveOperation) (spans : List SourceSpan) :
    Except String Json := do
  let fields := [("units", Lean.toJson request.units),
    ("sourceBytes", Lean.toJson (spans.foldl (fun sum span => sum + (span.stop - span.start)) 0)),
    ("byteSpans", Lean.toJson (spans.map fun span => [span.start, span.stop]))]
  let refused (r : Refusal) (proposed : List (String × Json)) : Except String Json := do
    return Json.mkObj (fields ++ proposed ++ [("refusal", Json.mkObj (← explain r).fields)])
  match state.propose request existing with
  | .error why => refused why []
  | .ok (move, orders) =>
    let proposed := [("operation", operationJson move orders)]
    match state.apply (.batch [move] orders) existing with
    | .error why => refused why proposed
    | .ok after => return Json.mkObj (fields ++ proposed ++ [("guarantee", .str after.layout.strength.label)])

/-- Try each range against the same checked placement. Smaller ranges come
first, ties in source order. A refusal never prunes any larger range. -/
def run (state : GraphState) (chunks : List Resolved.ChunkPlacement)
    (existing : List String) (excluded : List ChunkOwner) (request : Request) : Except String Json := do
  let some ⟨_, file, placement⟩ := chunks.find? (·.chunk == request.chunk)
    | throw s!"discovery chunk `{request.chunk}` has no placement"
  let some part := state.parts.find? (·.file.name == file)
    | throw s!"discovery module `{file}` is missing from the graph"
  let nodes := part.file.nodes
  unless request.stop ≤ nodes.size do throw s!"discovery range exceeds the {nodes.size} source units"
  let some residual := part.modules.find? (·.name == file)
    | throw s!"discovery module `{file}` has no residual"
  let rows ← graphUnitsToFileOrdinals part.base nodes.size residual.body
  let residualUnits := Std.HashSet.ofList (rows.map (·.1.toNat))
  let eligible (unit : Nat) := residualUnits.contains unit && (placement.ownership.units[unit]?.any (·.owner.isNone))
  unless eligible request.seed do throw "discovery seed must be an unclaimed executable unit"
  let mut first := request.seed
  let mut past := request.seed + 1
  while first > request.start && eligible (first - 1) do first := first - 1
  while past < request.stop && eligible past do past := past + 1
  let text := ESTreeSource.Text.ofText part.file.source
  let explain := ({ excluded } : Resolved.Progress).explainRefusal chunks []
  let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 part.file.source.toUTF8)
  let report (results : Array Json) (exhausted : Bool) := Json.mkObj [
    ("chunk", .str request.chunk), ("source", .str file), ("sourceSha256", .str digest),
    ("range", Lean.toJson [first, past]), ("seed", Lean.toJson request.seed),
    ("exhausted", .bool exhausted), ("candidates", .arr results)]
  let mut results := #[]
  for width in [1:past - first + 1] do
    let lo := max first (request.seed + 1 - width)
    let hi := min request.seed (past - width)
    for start in [lo:hi + 1] do
      if results.size == request.limit then return report results false
      let units := (List.range width).map (start + ·)
      let spans ← units.mapM (byteSpan text nodes)
      let move : MoveOperation := { source := file, target := request.target, units }
      results := results.push (← candidate state existing explain move spans)
  return report results true

end EsmSplit.Approaches.Operations.ExtractionDiscovery

end
