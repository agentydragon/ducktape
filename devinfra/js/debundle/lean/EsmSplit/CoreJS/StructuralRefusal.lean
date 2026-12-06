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
  | nonLocalAllocation
  | movedRegionAccess
  | opaqueUnitContext
  | unsupportedSparseArrayHole
  deriving Repr, DecidableEq, Inhabited

def StructuralRefusalCode.label : StructuralRefusalCode → String
  | .nonLocalAllocation => "structural_non_local_allocation"
  | .movedRegionAccess => "structural_moved_region_access"
  | .opaqueUnitContext => "structural_opaque_unit_context"
  | .unsupportedSparseArrayHole => "structural_unsupported_sparse_array_hole"

/-- Region evidence already available when the linked checker diagnoses a
window reaching a moved region. `accessingUnit` is absent when the refusal
only establishes that the region is exposed. -/
structure RegionWitness where
  unit : Nat
  accessingUnit : Option Nat := none
  deriving Repr, DecidableEq

/-- The source text and optional stable category travel together through the
structural decoder and checker. Unclassified failures still retain their text. -/
inductive StructuralRefusal where
  | unclassified (reason : String)
  | coded (code : StructuralRefusalCode) (reason : String)
  | withRegionWitness (code : Option StructuralRefusalCode) (reason : String) (witness : RegionWitness)
  | concreteLowering (error : CoreJS.LoweringError)
  deriving Repr, Inhabited

def StructuralRefusal.reason : StructuralRefusal → String
  | .unclassified reason | .coded _ reason => reason
  | .withRegionWitness _ reason _ => reason
  | .concreteLowering error => error.reason

def StructuralRefusal.reasonCode : StructuralRefusal → Option StructuralRefusalCode
  | .unclassified _ => none
  | .coded code _ => some code
  | .withRegionWitness code _ _ => code
  | .concreteLowering _ => none

def StructuralRefusal.loweringCause? : StructuralRefusal → Option CoreJS.LoweringRefusalCause
  | .concreteLowering error => error.cause?
  | .unclassified _ | .coded _ _ | .withRegionWitness _ _ _ => none

def StructuralRefusal.regionWitness? : StructuralRefusal → Option RegionWitness
  | .unclassified _ | .coded _ _ => none
  | .withRegionWitness _ _ witness => some witness
  | .concreteLowering _ => none

def StructuralRefusal.mapReason (f : String → String) : StructuralRefusal → StructuralRefusal
  | .unclassified reason => .unclassified (f reason)
  | .coded code reason => .coded code (f reason)
  | .withRegionWitness code reason witness => .withRegionWitness code (f reason) witness
  | .concreteLowering error => .concreteLowering (error.mapReason f)

end CoreJS.LinkedBehavior
