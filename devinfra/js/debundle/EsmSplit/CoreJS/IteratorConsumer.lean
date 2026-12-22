module

public import EsmSplit.CoreJS.Iterator
public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

/-! Synchronous iterator consumers parameterized by the call, binding and loop body operations. -/

namespace CoreJS

variable {W : World}

/-- Each element takes at most one step. Once the iterator is done, later
elements receive undefined and a binding throw cannot close it. -/
def bindArrayElements (call : Call W) (bindField : BindingPattern → Val → M W Unit) :
    List (Option BindingPattern) → Option IteratorCursor → M W (Option IteratorCursor)
  | [], cursor => pure cursor
  | pattern :: rest, cursor => do
    let result ← cursor.elim (pure none) (fun cursor => iteratorStep call cursor pattern.isSome)
    let value := (result.map Prod.fst).getD .undef
    let next := result.map Prod.snd
    let bound ← attempt (pattern.elim (pure ()) (fun p => bindField p value))
    match bound with
    | .ok _ =>
      bindArrayElements call bindField rest next
    | .error e =>
      match next with
      | none =>
        throwVal e
      | some cursor =>
        iteratorClose call cursor (.error e)

def bindArrayPattern (call : Call W) (fuel : Nat) (bindField : BindingPattern → Val → M W Unit)
    (elements : List (Option BindingPattern)) (rest : Option BindingPattern) (value : Val) :
    M W Unit := do
  let cursor ← getIterator call value
  let next ← bindArrayElements call bindField elements (some cursor)
  match rest with
  | none =>
    match next with
    | none =>
      pure ()
    | some cursor =>
      iteratorClose call cursor (.ok ())
  | some p =>
    let values ← next.elim (pure []) (collectIterator call fuel)
    bindField p (.obj (← alloc (arrayObject values)))

/-- A failed iterator step propagates directly. A break, return, or throw from
the loop body or its binding closes the iterator. -/
def loopIterator (call : Call W) (iteration : Val → M W Flow) : Nat → IteratorCursor → M W Flow
  | 0, _ => outOfFuel
  | n + 1, cursor => do
    let some (value, next) ← iteratorStep call cursor | pure .normal
    match ← attempt (iteration value) with
    | .ok .normal | .ok .cont =>
      loopIterator call iteration n next
    | .ok .brk =>
      iteratorClose call next (.ok .normal)
    | .ok (.ret v) =>
      iteratorClose call next (.ok (.ret v))
    | .ok (.breakTo label) =>
      iteratorClose call next (.ok (.breakTo label))
    | .ok (.continueTo label) =>
      iteratorClose call next (.ok (.continueTo label))
    | .error e =>
      iteratorClose call next (.error e)

end CoreJS

end
