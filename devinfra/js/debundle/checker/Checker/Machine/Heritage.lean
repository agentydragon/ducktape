module

public import Checker.Machine.Region
public import EsmSplit.CoreJS.ClassParentLookup
public import EsmSplit.CoreJS.Footprint.Frame

public section

namespace Debundle.Checker.MachineHeritage

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineRegion

variable {w : World} {s : State w} {env : Env} {y : Name}

abbrev Constructor := Option (List Stmt × SuperCall × Func)

/-- The two observations made by a named class heritage expression.
The prototype address is copied, without reading the prototype object. -/
structure Parent (s : State w) (env : Env) (y : Name) where
  cell : Addr
  base : Addr
  proto : Addr
  bound : env.vars.lookup y = some cell
  live : ∀ {u} (t : State u) (inner : Env), inner.vars.lookup y = some cell →
    (∀ b, s.cellAt cell = some b → t.cellAt cell = some b) →
    (∀ o, s.objAt base = some o → t.objAt base = some o) →
    readVar inner y t = .ok (.obj base) t ∧
    ∀ call : Call u, classParents call (.obj base) t = .ok (base, some proto) t

def parent? (s : State w) (env : Env) (y : Name) : Option (Parent s env y) := do
  let ⟨cell,bound⟩ ← (env.vars.lookup y).attach
  match atCell : s.cellAt cell with
  | some ⟨some (.obj a),_⟩ =>
    let ⟨o,found⟩ ← (s.objAt a).attach
    match code : o.code, own : o.props.lookup (PropertyKey.str "prototype") with
    | some (.closure f _ _), some (.data (.obj p) _ _ _) =>
      let .isTrue ok := (inferInstance : Decidable (o.proxy = none ∧ f.kind = .classCtor)) | none
      return ⟨cell,a,p,bound,by
        intro u t inner lookup cells heap
        constructor
        · simp only [readVar,lookup,getState,M.bind_apply,cells _ atCell]
          rfl
        exact fun call => classParents_ownPrototype call (heap _ found) ok.1 code ok.2 own⟩
    | _, _ => none
  | _ => none

private theorem other {self : Bool} {name : Name} {inner : Env} {t : State w}
    (different : self → y ≠ name) (scope : selfScope env self name s = .ok inner t) :
    inner.vars.lookup y = env.vars.lookup y := by
  cases self with
  | false => cases scope; rfl
  | true =>
    simp only [selfScope, ↓reduceIte, declare] at scope
    obtain ⟨_, _, made, scope⟩ := bind_ok scope
    unfold newCells at made
    obtain ⟨_, _, _, rest⟩ := bind_ok made
    unfold newCells at rest
    cases rest
    cases scope
    simp [List.lookup_cons, show (y == name) = false by simpa using different rfl]

/-- ClassDefinitionEvaluation after the heritage has been resolved. Keep
the machine's member and declaration frames, including all nested fuel. -/
@[expose] def start (env : Env) (name : DisplayName) (self : Bool) (ctor : Constructor) (a p : Addr) :
    M w (Env × Addr × Addr × Env) := do
  let inner ← selfScope env self name.spelling
  let (proto, c, closed) ← derivedClassStart inner name (a, some p) ctor
  return (inner, proto, c, closed)

@[expose] def action (env : Env) (kind : DeclKind) (x : Name) (name : DisplayName) (self : Bool)
    (ms : List ClassMember) (ctor : Constructor) (a p : Addr) (n : Nat) : M w Flow := do
  let (inner, proto, c, closed) ← start env name self ctor a p
  Machine.run n (.members inner proto c ms,
    [.derivedMembers inner name self ms ctor c closed, .declStmt env kind x]) >>= Ret.flow?

/-- Charge one tick each for declaration entry, class entry, GetValue
and the heritage frame. A fresh class name must not shadow the parent. -/
theorem Parent.enter {u : World} (parent : Parent s env y) (kind : DeclKind) (x : Name)
    (name : DisplayName) (self : Bool) (ms : List ClassMember) (ctor : Constructor)
    (different : self → y ≠ name.spelling) (t : State u)
    (cell : t.cellAt parent.cell = s.cellAt parent.cell)
    (heap : t.objAt parent.base = s.objAt parent.base) (n : Nat) :
    Machine.execStmt (n+2+4) env (.decl kind x (.derived name self (.var y) ms ctor)) t =
      action env kind x name self ms ctor parent.base parent.proto (n+2) t := by
  let k := [Frame.declStmt env kind x]
  change ((Next.over k <$> guarded (do
    let inner ← selfScope env self name.spelling
    pure (.expr inner (.var y), [.derivedParent inner name self ms ctor]))) >>=
      Machine.run (n+4) >>= Ret.flow?) t = _
  simp only [action, start, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases scope : selfScope env self name.spelling t with
  | ok inner mid =>
    have kept := selfScope_keeps env self name.spelling (Extends.refl t)
    rw [scope] at kept
    change Extends t mid at kept
    obtain ⟨live, lookup⟩ := parent.live mid inner ((other different scope).trans parent.bound)
      (fun b found => kept.cells _ b (cell.trans found)) (fun o found => kept.objs _ o (heap.trans found))
    change (Machine.run (n+4) (.expr inner (.var y), .derivedParent inner name self ms ctor :: k) >>=
      Ret.flow?) mid = _
    rw [M.bind_apply, Evaluates.named live _ (n+3), ← M.bind_apply]
    change ((Next.over k <$> guarded (do
      let parents ← classParents (Machine.call (n+2)) (.obj parent.base)
      let (pr,b,e) ← derivedClassStart inner name parents ctor
      pure (.members inner pr b ms, [.derivedMembers inner name self ms ctor b e]))) >>=
        Machine.run (n+2) >>= Ret.flow?) mid = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, lookup]
    cases derivedClassStart inner name (parent.base, some parent.proto) ctor mid with
    | ok tuple _ => obtain ⟨_, _, _⟩ := tuple; rfl
    | _ => rfl
  | _ => rfl

end Debundle.Checker.MachineHeritage

end
