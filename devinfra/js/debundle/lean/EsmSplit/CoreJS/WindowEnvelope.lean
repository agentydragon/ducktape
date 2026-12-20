module

public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure

public section

/-! Follow the linked heap from the window's roots. A path into the
moved region explains a refusal independently of any execution proof. -/

namespace CoreJS.LinkedBehavior

/-- A record by kind and the unit owning its region; region 0 holds the promises. -/
def _root_.CoreJS.HeapNode.describe : HeapNode → String
  | .obj a => s!"object {a.index} of {if a.region == 0 then "the promises" else s!"unit {a.region - 1}"}"
  | .cell a => s!"binding {a.index} of {if a.region == 0 then "the promises" else s!"unit {a.region - 1}"}"

/-- The records a node points to in `ready`. -/
private def edgesOf {w} (ready : State w) : HeapNode → List HeapNode
  | .obj a => ((ready.objAt a).map Obj.nodes).getD []
  | .cell a => ((ready.cellAt a).map Binding.nodes).getD []

private def rowNodes {w} (ready : State w) (q : Nat) : Array HeapNode :=
  ((ready.heap[q]?).getD #[]).mapIdx (fun i _ => HeapNode.obj ⟨q, i⟩) ++
    ((ready.cells[q]?).getD #[]).mapIdx (fun i _ => HeapNode.cell ⟨q, i⟩)

private structure EnvelopeVisit where
  root : RegionPathRoot
  node : HeapNode
  stepsRev : List HeapNode := []

private def EnvelopeVisit.atRoot (root : RegionPathRoot) : EnvelopeVisit :=
  { root, node := root.node }

private def EnvelopeVisit.follow (visit : EnvelopeVisit) (node : HeapNode) : EnvelopeVisit :=
  { visit with node, stepsRev := node :: visit.stepsRev }

/-- Depth-first closure. An edge into region `r` stops it with the path from
the window's root. The pending visits share previously traversed path tails. -/
private partial def closeFrom {w} (ready : State w) (r : Nat) (safeRegion : Nat → Bool) (stack : Array EnvelopeVisit)
    (seen : Std.HashSet HeapNode) : Except EnvelopeVisit (Std.HashSet HeapNode) :=
  match stack.back? with
  | none => .ok seen
  | some visit =>
    let stack := stack.pop
    if safeRegion visit.node.addr.region || seen.contains visit.node then
      closeFrom ready r safeRegion stack seen
    else
      let targets := edgesOf ready visit.node
      match targets.find? (·.addr.region == r) with
      | some target => .error (visit.follow target)
      | none => closeFrom ready r safeRegion (stack ++ targets.toArray.map visit.follow) (seen.insert visit.node)

/-- Propose the envelope for a window: its units' regions whole, plus every
record reachable from them, their captures, the handed objects and the
promises. Fails with a concrete path into region `r`. -/
def keptEnvelope {w} (ready : State w) (pre crossed : List PreparedUnit) (r : Nat) (safeRegion : Nat → Bool) :
    Except RegionAccessPath (Std.HashSet Nat × Std.HashSet HeapNode) := do
  let window := pre.map (fun u => (u, RegionWindowUnit.mk u.unit.id .alreadyEvaluated)) ++
    crossed.map (fun u => (u, RegionWindowUnit.mk u.unit.id .wouldBeCrossed))
  let K : Std.HashSet Nat := window.foldl (fun k (u, _) => k.insert (u.unit.id + 1)) {}
  let owners : Std.HashMap Nat (PreparedUnit × RegionWindowUnit) :=
    window.foldl (fun owners entry => owners.insert (entry.1.unit.id + 1) entry) {}
  let mut stack := (rowNodes ready 0).map (EnvelopeVisit.atRoot ∘ .linkedRecord)
  for q in K.toList do
    if let some (_, owner) := owners[q]? then
      stack := stack ++ (rowNodes ready q).map (EnvelopeVisit.atRoot ∘ .unitRegion owner)
  for a in ready.world.handed do
    stack := stack.push (EnvelopeVisit.atRoot (.handedObject a))
  for (u, accessor) in window do
    stack := stack ++ u.nodes.get.toArray.map
      (fun node => EnvelopeVisit.atRoot (.unitCapture accessor node none))
  let path (visit : EnvelopeVisit) : RegionAccessPath :=
    let root := match visit.root with
      | .unitCapture accessor node _ =>
        let capture := owners[accessor.id + 1]?.bind (fun (u, _) => u.unit.captureOf? node)
        .unitCapture accessor node capture
      | root => root
    regionAccessPath ready root visit.stepsRev.reverse
  if let some visit := stack.find? (·.node.addr.region == r) then
    throw (path visit)
  let N ← (closeFrom ready r safeRegion stack {}).mapError path
  return (K, N)

def windowEnvelope {w} (ready : State w) (pre crossed : List PreparedUnit) (pivot : LinkedUnit)
    (safeRegion : Nat → Bool) :
    Except StructuralRefusal (Std.HashSet Nat × Std.HashSet HeapNode) :=
  (keptEnvelope ready pre crossed (pivot.id + 1) safeRegion).mapError fun path =>
    let exposure := if path.steps.isEmpty then
        s!"{path.root.node.describe} inside it"
      else
        let node := (path.steps.dropLast.getLast?.map RegionPathStep.node).getD path.root.node
        s!"{node.describe}, which points into it"
    .region ⟨movedRegionSubject pivot, .linkedState (some path)⟩
      s!"the linked state already exposes the region of unit {pivot.id}: the moved window reaches {exposure}"

end CoreJS.LinkedBehavior

end
