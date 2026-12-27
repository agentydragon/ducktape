module

public import Seed
import Transform

/-- The proof uses the private import; the statement does not mention it. -/
public theorem PrivateImport.next_value : Seed.double 2 + 1 = 5 :=
  (rfl : Transform.next 2 = 5)
