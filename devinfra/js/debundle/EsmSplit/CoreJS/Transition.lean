module

public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS

variable {W : World} {α β : Type}

/-- Continue from an already computed result. Only success supplies a state
to the continuation. In particular, a stop keeps its diagnostic and state. -/
def Res.bindM (r : Res W α) (k : α → M W β) : Res W β :=
  match r with
  | .ok a t => k a t
  | .throw v t => .throw v t
  | .unknown why t => .unknown why t
  | .fuel => .fuel
  | .violated p => .violated p

end CoreJS

end
