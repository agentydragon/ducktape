module

public import EsmSplit.CoreJS.ClassMethodShape
public import EsmSplit.CoreJS.HeapGraph
public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

namespace CoreJS.LinkedBehavior

/-- A class declaration initializes the source binding outside the pivot region. Its
methods have literal keys, and its captured environment stays inside the caller's envelope. -/
inductive ClassAliasOwner (r : Nat) (src : Addr) (allowed : HeapNode → Bool) : LinkedUnit → Prop where
  | mk {id : Nat} {env : Env} {x : Name} {name : DisplayName} {self : Bool} {ctor : Func} {ms : List ClassMember}
      (addr : env.vars.lookup x = some src) (outside : id + 1 ≠ r) (methods : literalMethods ms = true)
      (capture : (env.capture (Expr.cls name self ctor ms).free).nodes.all allowed = true) :
      ClassAliasOwner r src allowed (id, .decl .var x (.cls name self ctor ms), env)

def classAliasOwner? (r : Nat) (src : Addr) (allowed : HeapNode → Bool) :
    (u : LinkedUnit) → Option (PLift (ClassAliasOwner r src allowed u))
  | (id, .decl .var x (.cls name self ctor ms), env) =>
    if h : env.vars.lookup x = some src ∧ id + 1 ≠ r ∧ literalMethods ms = true ∧
        (env.capture (Expr.cls name self ctor ms).free).nodes.all allowed = true then
      some ⟨.mk h.1 h.2.1 h.2.2.1 h.2.2.2⟩
    else none
  | _ => none

end CoreJS.LinkedBehavior

end
