module

public import Operations.Machine.RegExp

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

/-- Each tag carries the actual check for this pair of schedules. -/
inductive Dispatch (ps : List HostPromise) (s : State World.probe)
    (us vs : List LinkedUnit) : Type where
  | direct (swap : DirectSwap ps s us vs)
  | factory (swap : FactorySwap ps s us vs)
  | directReader (swap : DirectReader ps s us vs)
  | factoryReader (swap : FactoryReader ps s us vs)

/-- Pick one recognizer before allocating a reader or consulting promises.
A literal may precede a direct constructor, but never a factory call.
Leave every script, capture and reached-state check to the recognizer. -/
def dispatch? (ps : List HostPromise) (s : State World.probe)
    (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (Dispatch ps s us vs) :=
  match us with
  | [a,b] =>
    match a.stmt, b.stmt with
    | .decl _ _ (.new ..), .decl _ _ (.regexp _)
    | .decl _ _ (.regexp _), .decl _ _ (.new ..)
    | .decl _ _ (.new ..), .decl .const _ (.num _)
    | .decl .const _ (.num _), .decl _ _ (.new ..) =>
      (directSwap? ps s [a,b] vs plan).map fun swap => .direct swap.down
    | .decl .var _ (.call ..), .decl .var _ (.num _)
    | .decl .var _ (.call ..), .decl .var _ (.obj _)
    | .decl .var _ (.call ..), .decl .var _ (.regexp _) =>
      (factorySwap? ps s [a,b] vs plan).map fun swap => .factory swap.down
    | _, _ => none
  | [a,b,c] =>
    match b.stmt, c.stmt with
    | .decl .var _ (.new ..), .decl .var _ (.regexp _) =>
      (directReader? ps s [a,b,c] vs plan).map fun swap => .directReader swap.down
    | .decl .var _ (.call ..), .decl .var _ (.num _)
    | .decl .var _ (.call ..), .decl .var _ (.obj _)
    | .decl .var _ (.call ..), .decl .var _ (.regexp _) =>
      (factoryReader? ps s [a,b,c] vs plan).map fun swap => .factoryReader swap.down
    | _, _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineRegExp

end
