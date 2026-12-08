module

public import EsmSplit.ESTree.Node
public import Std.Data.HashSet

@[expose] public section

/-!
# A class declaration's references to itself

A class has an inner binding of its own name. Its heritage and body resolve that name there (`.nested`),
not to the module binding its declaration creates, yet both share one spelling. A rename that respells
the module binding must respell these references too, or the printed body names an unbound global.

The inner binding has no declaring identifier below the class (the class id resolves to the module
binding), while every other binding of that name inside the class has one. So the inner binding's
binders are those of the name's references there, less those of its declarations there.
-/

namespace ESTree.ClassSelf

private partial def patternIds : Pattern → Array Identifier
  | .identifier id => #[id]
  | .object properties => properties.flatMap fun
    | .property _ value _ => patternIds value
    | .rest argument => patternIds argument
  | .array elements => elements.flatMap fun e => (e.map patternIds).getD #[]
  | .rest argument => patternIds argument
  | .assign left _ => patternIds left
  | .member _ => #[]

/-- The identifiers that declare a binding at `node` itself. -/
private def declaredAt : Node → Array Identifier
  | .declarator d => patternIds d.id
  | .stmt (.declaration (.function_ f)) | .expr (.function_ f) | .expr (.arrow f) =>
    f.id.toArray ++ f.params.flatMap patternIds
  | .stmt (.declaration (.class_ c)) | .expr (.class_ c) => c.id.toArray
  | .catchClause c => (c.param.map patternIds).getD #[]
  | _ => #[]

/-- Add the nested binders that references and declarations of `name` below `node` use. -/
private partial def binders (name : String) (node : Node) (found : Std.HashSet Nat × Std.HashSet Nat) :
    Std.HashSet Nat × Std.HashSet Nat :=
  let (refs, decls) := found
  let decls := (declaredAt node).foldl (init := decls) fun decls id =>
    if id.name == name then (id.binder.map decls.insert).getD decls else decls
  let refs := match node with
    | .identifier id =>
      if id.name == name && id.binding == some .nested then (id.binder.map refs.insert).getD refs else refs
    | _ => refs
  node.children.foldl (init := (refs, decls)) fun found child => binders name child found

private def declaredClass : ModuleItem → Option Class
  | .statement (.declaration (.class_ c)) | .exportNamed { declaration := some (.class_ c), .. }
  | .exportDefault (.class_ c) => some c
  | _ => none

/-- References to the inner binding of the class a top-level unit declares. -/
structure Binding where
  private name : String
  private refs : Std.HashSet Nat
  private decls : Std.HashSet Nat

/-- Materialize the binder sets once per unit. Returning an identifier predicate here would let
Lean defer the class walk until each predicate application. -/
def ofItem (item : ModuleItem) : Option Binding :=
  match declaredClass item with
  | some { id := some self, superClass, body, .. } =>
    let nodes := #[Node.classBody body] ++ superClass.toArray.map Node.ofExpr
    let (refs, decls) := nodes.foldl (init := ({}, {})) fun found node => binders self.name node found
    some ⟨self.name, refs, decls⟩
  | _ => none

/-- Whether `id` refers to that class's inner binding. -/
def references (binding : Option Binding) (id : Identifier) : Bool :=
  binding.any fun self =>
    id.name == self.name && id.binding == some .nested &&
      id.binder.any fun b => self.refs.contains b && !self.decls.contains b

end ESTree.ClassSelf

end
