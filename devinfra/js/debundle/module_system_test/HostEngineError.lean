module

import EsmSplit.CoreJS.ObjectModel

open CoreJS

example : Val.engineError (.error .type "model diagnostic") = true := rfl
example : Val.engineError (.obj ⟨0, 0⟩) = false := rfl
