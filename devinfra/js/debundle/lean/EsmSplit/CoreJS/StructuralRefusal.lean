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
  deriving Repr, Inhabited

def StructuralRefusal.reason : StructuralRefusal → String
  | .unclassified reason | .coded _ reason => reason
  | .withRegionWitness _ reason _ => reason

def StructuralRefusal.reasonCode : StructuralRefusal → Option StructuralRefusalCode
  | .unclassified _ => none
  | .coded code _ => some code
  | .withRegionWitness code _ _ => code

def StructuralRefusal.regionWitness? : StructuralRefusal → Option RegionWitness
  | .unclassified _ | .coded _ _ => none
  | .withRegionWitness _ _ witness => some witness

def StructuralRefusal.mapReason (f : String → String) : StructuralRefusal → StructuralRefusal
  | .unclassified reason => .unclassified (f reason)
  | .coded code reason => .coded code (f reason)
  | .withRegionWitness code reason witness => .withRegionWitness code (f reason) witness

end CoreJS.LinkedBehavior
