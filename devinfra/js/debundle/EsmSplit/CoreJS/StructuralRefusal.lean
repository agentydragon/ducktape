module

public import EsmSplit.CoreJS.Footprint.HeapNode
public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.LinkedScheduleDifference

@[expose] public section

namespace CoreJS

/-- Actionable kinds of concrete lowering refusal. Keep these attached to the
failure that produced the readable reason; census consumers must not recover
them by interpreting that reason. -/
inductive LoweringRefusalCause where
  | unsupportedGlobal (name : String)
  | unsupportedLinkedExpressionImport
  | unsupportedLinkedExpressionMeta
  deriving DecidableEq, Repr, Inhabited

/-- A linked-lowering failure keeps its user-facing message and, where known,
the typed cause from the rejecting branch. Other refusals retain their message
without claiming one of the actionable causes. -/
inductive LoweringError where
  | unclassified (reason : String)
  | caused (cause : LoweringRefusalCause) (reason : String)
  deriving Repr, Inhabited

def LoweringError.reason : LoweringError → String
  | .unclassified reason | .caused _ reason => reason

def LoweringError.cause? : LoweringError → Option LoweringRefusalCause
  | .unclassified _ => none
  | .caused cause _ => some cause

def LoweringError.mapReason (f : String → String) : LoweringError → LoweringError
  | .unclassified reason => .unclassified (f reason)
  | .caused cause reason => .caused cause (f reason)

instance : ToString LoweringError := ⟨LoweringError.reason⟩

end CoreJS

namespace CoreJS.LinkedBehavior

/-- Stable categories for known limits of the compiled structural checker. -/
inductive StructuralRefusalCode where
  | nonLocalAllocation (pivot : Nat)
  | movedRegionAccess
  | opaqueUnitContext
  | unsupportedSparseArrayHole
  | initializerMayThrowAhead (pivot : Nat) (missingHostPromises : List HostPromise := [])
  deriving Repr, DecidableEq, Inhabited

/-- The position of an implicated unit in this particular frame check. -/
inductive MovedRegionAccessPosition where
  | alreadyEvaluated
  | wouldBeCrossed
  deriving DecidableEq, Repr

structure RegionWindowUnit where
  id : Nat
  position : MovedRegionAccessPosition
  deriving DecidableEq, Repr

structure RegionBinding where
  name : Name
  addr : Addr
  deriving DecidableEq, Repr

inductive RegionCapture where
  | binding (binding : RegionBinding)
  | homeObject (addr : Addr)
  | receiver (addr : Addr)
  deriving DecidableEq, Repr

/-- The reason the scope check cannot isolate a unit from a protected region. -/
inductive UnitRegionAccess where
  | runsInRegion
  | captures (node : HeapNode) (capture : Option RegionCapture)
  deriving DecidableEq, Repr

/-- The root of a path through the linked state. The window can use each
unit's whole region and its resolved captures. -/
inductive RegionPathRoot where
  | unitRegion (owner : RegionWindowUnit) (node : HeapNode)
  | unitCapture (accessor : RegionWindowUnit) (node : HeapNode) (capture : Option RegionCapture)
  | handedObject (addr : Addr)
  | linkedRecord (node : HeapNode)
  deriving DecidableEq, Repr

inductive RegionPathStep where
  | record (node : HeapNode)
  | closureCapture (capture : RegionCapture)
  | opaqueCapture (slot : Nat) (addr : Addr)
  deriving DecidableEq, Repr

/-- An actual record path, in order from its root to the protected region. -/
structure RegionAccessPath where
  root : RegionPathRoot
  steps : List RegionPathStep
  deriving DecidableEq, Repr

inductive ProtectedRegion where
  | movedAllocation (pivot : Nat) (bindings : List RegionBinding)
  | readBinding (pivot : Nat) (binding : RegionBinding)
  deriving DecidableEq, Repr

inductive RegionRefusalCause where
  | windowScope (unit : RegionWindowUnit) (access : UnitRegionAccess)
  | linkedState (path : Option RegionAccessPath)
  | readOutsideUnits
  deriving DecidableEq, Repr

structure RegionWitness where
  subject : ProtectedRegion
  cause : RegionRefusalCause
  deriving DecidableEq, Repr

/-- The source text and optional stable category travel together through the
structural decoder and checker. Unclassified failures still retain their text. -/
inductive StructuralRefusal where
  | unclassified (reason : String)
  | coded (code : StructuralRefusalCode) (reason : String)
  | region (witness : RegionWitness) (reason : String)
  | linkedSchedule (difference : LinkedScheduleDifference) (reason : String)
  | concreteLowering (error : CoreJS.LoweringError)
  deriving Repr, Inhabited

def StructuralRefusal.reason : StructuralRefusal → String
  | .unclassified reason | .coded _ reason => reason
  | .region _ reason => reason
  | .linkedSchedule _ reason => reason
  | .concreteLowering error => error.reason

def StructuralRefusal.loweringCause? : StructuralRefusal → Option CoreJS.LoweringRefusalCause
  | .concreteLowering error => error.cause?
  | .unclassified _ | .coded _ _ | .region _ _ | .linkedSchedule _ _ => none

def StructuralRefusal.mapReason (f : String → String) : StructuralRefusal → StructuralRefusal
  | .unclassified reason => .unclassified (f reason)
  | .coded code reason => .coded code (f reason)
  | .region witness reason => .region witness (f reason)
  | .linkedSchedule difference reason => .linkedSchedule difference (f reason)
  | .concreteLowering error => .concreteLowering (error.mapReason f)

end CoreJS.LinkedBehavior

end
