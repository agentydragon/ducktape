module

public import ESTree.Node
public import ESTree.PatternBindings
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

/-- The identifiers that declare a binding at `node` itself. -/
def declaredAt : Node → Array Identifier
  | .declarator d => d.id.bindingIds
  | .stmt (.declaration (.function_ f)) | .expr (.function_ f) | .expr (.arrow f) =>
    f.id.toArray ++ f.params.flatMap Pattern.bindingIds
  | .stmt (.declaration (.class_ c)) | .expr (.class_ c) => c.id.toArray
  | .catchClause c => c.param.elim #[] Pattern.bindingIds
  | _ => #[]

/-- Add the nested binders that references and declarations of `name` below `node` use. -/
partial def binders (name : String) (node : Node) (found : Std.HashSet Nat × Std.HashSet Nat) :
    Std.HashSet Nat × Std.HashSet Nat :=
  let (refs, decls) := found
  let decls := (declaredAt node).foldl (init := decls) fun decls id =>
    if id.name == name then (id.binder.map decls.insert).getD decls else decls
  let refs := match node with
    | .identifier id =>
      if id.name == name && id.binding == some .nested then (id.binder.map refs.insert).getD refs else refs
    | _ => refs
  -- A nested declaration binds both its outer lexical name and its own
  -- implicit inner name. Neither is a reference to the enclosing class.
  let shadows := match node with
    | .stmt (.declaration (.class_ { id := some id, .. })) | .expr (.class_ { id := some id, .. }) =>
      id.name == name
    | _ => false
  if shadows then (refs, decls) else
    node.children.foldl (init := (refs, decls)) fun found child => binders name child found

def declaredClass : ModuleItem → Option Class
  | .statement (.declaration (.class_ c)) | .exportNamed { declaration := some (.class_ c), .. }
  | .exportDefault (.class_ c) => some c
  | _ => none

/-- References to the inner binding of the class a top-level unit declares. -/
structure Binding where
  name : String
  refs : Std.HashSet Nat
  decls : Std.HashSet Nat

/-- Materialize the binder sets once per unit. Returning an identifier predicate here would let
Lean defer the class walk until each predicate application. -/
def ofClass (c : Class) : Option Binding :=
  match c with
  | { id := some self, superClass, body, .. } =>
    let nodes := #[Node.classBody body] ++ superClass.toArray.map Node.ofExpr
    let (refs, decls) := nodes.foldl (init := ({}, {})) fun found node => binders self.name node found
    some ⟨self.name, refs, decls⟩
  | _ => none

def ofItem (item : ModuleItem) : Option Binding :=
  (declaredClass item).bind ofClass

/-- Inner binding of a declaration, if referenced. A named class expression
also has its own identifier as a definition of that same binding. -/
def inner? (c : Class) : Option Nat := do
  let self ← ofClass c
  self.refs.toList.find? (!self.decls.contains ·)

/-- Whether `id` refers to that class's inner binding. -/
def references (binding : Option Binding) (id : Identifier) : Bool :=
  binding.any fun self =>
    id.name == self.name && id.binding == some .nested &&
      id.binder.any fun b => self.refs.contains b && !self.decls.contains b

end ESTree.ClassSelf

end
