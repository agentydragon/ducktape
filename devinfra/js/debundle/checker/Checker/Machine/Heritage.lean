module

public import Checker.Machine.Reduction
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

theorem localAction {r : Nat} {R : Addr → Prop} {x : Name} {kind : DeclKind} {ms : List ClassMember}
    (name : DisplayName) (self : Bool) (ctor : Constructor) (a p : Addr) (n : Nat)
    (own : ∀ c, env.vars.lookup x = some c → c.region = r)
    (keys : MemberOperands w r R ms)
    (safe : ∀ {s t : State w} {inner}, s.region = r → selfScope env self name.spelling s = .ok inner t →
      ∀ (c : Addr) (m : ClassMember), m ∈ ms →
        StaticOperand w r R {inner with this := .obj c, home := some c} m) :
    Local r R (action env kind x name self ms ctor a p n : M w Flow) := by
  simp only [action, start, derivedClassStart, bind_assoc, pure_bind]
  refine (local_selfScope _ _ _).bind fun inner ⟨_, _, region, scope⟩ => ?_
  refine (local_alloc _).bind fun proto ⟨_, _, hr, hp⟩ => ?_
  have protoOwn := (alloc_region hp).trans hr
  refine (local_alloc _).bind fun c ⟨_, _, hr, hc⟩ => ?_
  have ctorOwn := (alloc_region hc).trans hr
  refine (local_initializeObj protoOwn _).bind' fun _ => Local.bind' ?_ ?_
  · have h := (uncaughtNil (w := w)).cons (.declStmt env kind x) (fun _ _ => rfl)
    refine members protoOwn ctorOwn inner keys
      (h.cons (.derivedMembers inner name self ms ctor c {inner with home := some proto}) (fun _ _ => rfl)) ?_ n
    intro i fields
    cases i with
    | zero => exact local_outOfFuel
    | succ i =>
      refine advance (n := i) (next := fun v => (.ret (.val v), [])) h ?_
        (fun v _ => declarationFrame own kind i v)
      unfold derivedClassFinish finishDerivedMembers
      refine Local.bind' ?_ fun _ => (localInitSelf region scope _).bind' fun _ => ?_
      · split
        · exact local_pure _
        · exact local_modifyObj ctorOwn _
      exact (staticFields ctorOwn _ i (safe region scope c) fields).bind' fun _ => local_pure _
  · intro v
    cases v <;> first | exact local_unknown _ | exact local_pure _

def reduce? (peer : Nat) (s : State w) (n : Nat) :
    (u : LinkedUnit) → Option (MachineReduction.Reduction peer s n u)
  | (id, .decl kind x (.derived name self (.var y) ms ctor), env) => do
    let parent ← parent? s env y
    if ok : (self → y ≠ name.spelling) ∧ parent.cell.region ≠ peer+1 ∧ parent.base.region ≠ peer+1 ∧
        LinkedBehavior.inRegion (id+1) env x ∧ literalClassMembers ms then
      let allows := fun z => (env.vars.lookup z).any (fun a => a.region != peer+1)
      let ⟨fields⟩ ← statics (classReads allows self name.spelling) ms
      return ⟨action env kind x name self ms ctor parent.base parent.proto (n+4), by
        have reads : Readable (id+1) (fun a => a.region ≠ peer+1) env allows := by
          intro z allowed c found
          exact .inl (by simpa [allows, found] using allowed)
        exact localAction name self ctor _ _ _ (fun _ found => inRegion_owns ok.2.2.2.1 found)
          (literalMembers ok.2.2.2.2) fun region scope c =>
            fields w _ _ _ (reads.classScope region scope c), fun t stable =>
        parent.enter kind x name self ms ctor ok.1 t (stable.cells _ ok.2.1) (stable.heap _ ok.2.2.1) (n+2)⟩
    else none
  | _ => none

end Debundle.Checker.MachineHeritage

end
