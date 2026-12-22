module

public import EsmSplit.CoreJS.ArgumentEnvelope
public import EsmSplit.CoreJS.Footprint.HeapGraph
public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

namespace CoreJS.LinkedBehavior

/-- A direct call reads the protected cell as its first argument; neither the callee binding nor
the environment needed for its remaining arguments grants access to that cell or the pivot region. -/
inductive ClassAliasCall (r : Nat) (src : Addr) : LinkedUnit → Prop where
  | mk {id : Nat} {env : Env} {fn x : Name} {tail : List Expr} {a : Addr}
      (fnCell : env.vars.lookup fn = some a) (callee : ArgumentEnvelope r src (.cell a))
      (receiver : env.vars.lookup x = some src)
      (tailSafe : (env.capture (freeExprs tail)).nodes.all (readArgumentAllowed r src) = true) :
      ClassAliasCall r src (id, .expr (.call (.var fn) (.var x :: tail)), env)

def classAliasCall? (r : Nat) (src : Addr) : (u : LinkedUnit) → Option (PLift (ClassAliasCall r src u))
  | (_, .expr (.call (.var fn) (.var x :: tail)), env) => do
    match fnCell : env.vars.lookup fn with
    | some a =>
      if h : ArgumentEnvelope r src (.cell a) ∧ env.vars.lookup x = some src ∧
          (env.capture (freeExprs tail)).nodes.all (readArgumentAllowed r src) = true then
        return ⟨.mk fnCell h.1 h.2.1 h.2.2⟩
      else none
    | none => none
  | _ => none

end CoreJS.LinkedBehavior

end
