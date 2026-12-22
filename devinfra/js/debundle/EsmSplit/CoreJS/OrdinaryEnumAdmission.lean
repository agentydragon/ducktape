module

public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Modules.ProgramLink

public section

/-! Recognize an enum initializer and report its host premises from the linked
syntax alone. Moving the declaration still requires checking the linked cell,
the prototype and the crossed units. -/

namespace CoreJS.OrdinaryEnum

/-- The leaves and comma nodes of the lowered return expression. ESTree
lowering balances long comma sequences, so the proof follows that tree. -/
inductive Body where
  | receiver
  | field (key : String) (value : JSString)
  | numeric (key : String) (value : Float)
  | seq (left right : Body)

@[expose] def Body.expr (param : Name) : Body → Expr
  | .receiver => .var param
  | .field key value => .assign (.member (.var param) (.str (.text key))) (.str value)
  | .numeric key value => .assign (.member (.var param)
      (.assign (.member (.var param) (.str (.text key))) (.num value))) (.str (.text key))
  | .seq left right => .seq (left.expr param) (right.expr param)

@[expose] def Body.keys : Body → List String
  | .receiver => []
  | .field key _ => [key]
  | .numeric key value => [key, Num.toString value]
  | .seq left right => left.keys ++ right.keys

@[expose] def Body.depth : Body → Nat
  | .receiver => 1
  | .field .. => 3
  | .numeric .. => 5
  | .seq left right => max left.depth right.depth + 1

/-- Check every leaf against the actual parameter. The caller checks the
final operand for receiver identity and the decoded keys for distinctness. -/
def body? (param : Name) : (e : Expr) → Option ((b : Body) ×' e = b.expr param)
  | .var x => if h : x = param then some ⟨.receiver, by cases h; rfl⟩ else none
  | .assign (.member (.var x) (.str (.text key))) (.str value) =>
    if h : x = param then some ⟨.field key value, by cases h; rfl⟩ else none
  | .assign (.member (.var x) (.assign (.member (.var y) (.str (.text key))) (.num value))) (.str (.text name)) =>
    if h : x = param ∧ y = param ∧ name = key then
      some ⟨.numeric key value, by obtain ⟨rfl, rfl, rfl⟩ := h; rfl⟩
    else none
  | .seq left right => do
    let ⟨l, le⟩ ← body? param left
    let ⟨r, re⟩ ← body? param right
    return ⟨.seq l r, by rw [le, re]; rfl⟩
  | _ => none

@[expose] def Body.returnsReceiver : Body → Bool
  | .receiver => true
  | .field .. | .numeric .. => false
  | .seq _ right => right.returnsReceiver

@[expose] def factory (display : DisplayName) (param : Name) (b : Body) : Func :=
  .mk display .arrow false [param] [.ret (b.expr param)]

/-- A single checked declaration in its actual linked environment. -/
structure Site where
  id : Nat
  env : Env
  self : Name
  display : DisplayName
  param : Name
  body : Body
  cell : Addr
  linked : env.vars.lookup self = some cell
  owned : cell.region = id + 1
  nonempty : body.keys ≠ []
  distinct : body.keys.Nodup
  returns : body.returnsReceiver = true
  depth : 2 ≤ body.depth

@[expose] def Site.unit (p : Site) : LinkedUnit :=
  (p.id, .decl .var p.self (.call (.func (factory p.display p.param p.body))
    [.logical .or (.var p.self) (.obj [])]), p.env)

/-- The host-profile premises still missing for the fresh-allocation path of this enum. -/
@[expose] def Site.missingPromises (p : Site) (promises : List HostPromise) : List HostPromise :=
  (p.body.keys.map HostPromise.objectPrototypeOwnAbsent).filter (!promises.contains ·)

/-- Recognize the original arrow, its sole argument, the assignment tree,
the returned receiver and the linked address of this declaration. -/
@[expose] def site? : (u : LinkedUnit) → Option ((p : Site) ×' p.unit = u)
  | (id, .decl .var self (.call (.func (.mk display .arrow false [param] [.ret e]))
      [.logical .or (.var x) (.obj [])]), env) => do
    let ⟨b, body⟩ ← body? param e
    let some c := env.vars.lookup self | none
    if h : self = x ∧ env.vars.lookup self = some c ∧ c.region = id + 1 ∧ b.keys.Nodup ∧
        b.returnsReceiver = true ∧ 2 ≤ b.depth ∧ b.keys ≠ [] then
      let site : Site := ⟨id, env, self, display, param, b, c, h.2.1, h.2.2.1, h.2.2.2.2.2.2, h.2.2.2.1,
        h.2.2.2.2.1, h.2.2.2.2.2.1⟩
      return ⟨site, by rw [body, ← h.1]; rfl⟩
    else none
  | _ => none

end CoreJS.OrdinaryEnum
