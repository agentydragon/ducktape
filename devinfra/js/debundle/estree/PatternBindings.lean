module

public import ESTree.Syntax

@[expose] public section

namespace ESTree

/-- Binding identifiers in source order. Property keys and default expressions
can refer to bindings but do not introduce them. -/
partial def Pattern.bindingIds : Pattern → Array Identifier
  | .identifier id => #[id]
  | .rest p | .assign p _ => p.bindingIds
  | .object properties => properties.flatMap fun
    | .property _ p _ | .rest p => p.bindingIds
  | .array elements => elements.flatMap fun p => p.elim #[] Pattern.bindingIds
  | .member _ => #[]

end ESTree

end
