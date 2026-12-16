module

import EsmSplit.CoreJS.ObjectModel

example : Val.engineError (.error .type "model diagnostic") = true := rfl
example : Val.engineError (.obj ⟨0, 0⟩) = false := rfl
