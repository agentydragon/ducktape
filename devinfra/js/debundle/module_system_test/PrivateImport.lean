module

public import EsmSplit.Bundle
import EsmSplit.Plan

/-- The proof uses the private import; the statement does not mention it. -/
public theorem PrivateImport.empty_order : ([] : List EsmSplit.ModName) = [] :=
  (rfl : ({ entry := "entry", modules := [] } : EsmSplit.ModuleAssignment).order = [])
