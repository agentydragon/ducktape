module

public import EsmSplit.CoreJS.Runtime.Object.Access
public import EsmSplit.CoreJS.Runtime.Operators

@[expose] public section

namespace CoreJS

variable {W : World}

/-! ## Explicit global environment

Model [ResolveBinding](https://tc39.es/ecma262/#sec-resolvebinding) and
[Reference Records](https://tc39.es/ecma262/#sec-reference-record-specification-type) for lexical
cells and a [Global Environment Record](https://tc39.es/ecma262/#sec-global-environment-records).
The caller keeps the identifier name and supplies the call operation for accessors.
[GetValue](https://tc39.es/ecma262/#sec-getvalue) and strict
[PutValue](https://tc39.es/ecma262/#sec-putvalue) recheck object bindings at use time.

The model requires a complete ordinary global object and a declarative record.
An exotic or partially known global object cannot be represented by silently leaving properties out. -/

/-- Name resolution yields a reference, before evaluating an assignment's right-hand side. -/
inductive GlobalReference where
  | declarative (cell : Addr)
  | object (object : Addr)
  | unresolvable

/-- Resolve the cell before reading its value. An uninitialized local still
shadows the global declaration, even for `typeof`. -/
def Env.declarativeCell? (env : Env) (globals : List (Name × Addr)) (name : Name) : Option Addr :=
  env.vars.lookup name <|> globals.lookup name

/-- Consult the global object only after both declarative lookups miss. -/
def resolveGlobal (env : Env) (global : GlobalEnv) (name : Name) : M W GlobalReference := do
  match env.declarativeCell? global.declarative name with
  | some a =>
    pure (.declarative a)
  | none =>
    let _ ← getNonProxyObj global.object
    if (← lookupProp global.object (.str name)).isSome then
      pure (.object global.object)
    else
      pure .unresolvable

/-- Read a resolved reference. A deleted object binding becomes unresolvable. -/
def readGlobal (call : Call W) (name : Name) : GlobalReference → M W Val
  | .declarative a => readVar ⟨[(name, a)], .undef, none⟩ name
  | .object a => do
    if (← lookupProp a (.str name)).isNone then
      throwErr .reference s!"{name} is not defined"
    else
      getFrom call a (.obj a) (.str name)
  | .unresolvable => throwErr .reference s!"{name} is not defined"

/-- `typeof` suppresses only an unresolvable reference, not a TDZ or getter failure. -/
def typeofGlobal (call : Call W) (name : Name) (ref : GlobalReference) : M W Val := do
  match ref with
  | .unresolvable =>
    pure (.str "undefined")
  | _ =>
    let value ← readGlobal call name ref
    pure (.str (← lift (typeOf (← getState) value)))

/-- Strict assignment checks the binding again after evaluating the right-hand side. -/
def writeGlobal (call : Call W) (name : Name) (ref : GlobalReference) (v : Val) : M W Unit := do
  match ref with
  | .declarative a =>
    writeVar ⟨[(name, a)], .undef, none⟩ name v
  | .object a =>
    if (← lookupProp a (.str name)).isNone then
      throwErr .reference s!"{name} is not defined"
    else
      setProp call (.obj a) (.str name) v
  | .unresolvable =>
    throwErr .reference s!"{name} is not defined"

/-- Non-strict deletion of an environment binding; strict unqualified deletion is a syntax error. -/
def deleteGlobal (name : Name) : GlobalReference → M W Bool
  | .unresolvable => pure true
  | .declarative _ => pure false
  | .object a => do
    match (← getNonProxyObj a).props.lookup (.str name) with
    | none =>
      pure true
    | some p =>
      if p.configurable then
        writeObj a fun o => { o with props := o.props.filter (·.1 != .str name) }
        pure true
      else
        pure false

end CoreJS

end
