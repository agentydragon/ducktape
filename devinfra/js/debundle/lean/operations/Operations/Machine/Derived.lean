module

public import Operations.Machine.NestedArray
public import EsmSplit.CoreJS.ClassParentLookup

public section

namespace EsmSplit.Approaches.Operations.MachineDerived

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachinePathArray MachineNestedArray

variable {w : World} {r : Nat} {keep : Nat → Prop} {s : State World.probe} {env : Env}

abbrev Constructor := Option (List Stmt × SuperCall × Func)

/-- Check the parent's own data property in the state reached after the
child's class-name scope has been established. -/
structure Parent (keep : Nat → Prop) (s : State World.probe) (env : Env) (x : Name) where
  base : Addr
  proto : Addr
  live : ∀ {w} (t : State w), PreservedOn keep s t →
    readVar env x t = .ok (.obj base) t ∧
    ∀ call : Call w, classParents call (.obj base) t = .ok (base, some proto) t

def parent? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (env : Env) (x : Name) :
    Option (Parent keep s env x) := do
  let ⟨cell,bound⟩ ← (env.vars.lookup x).attach
  let .isTrue safe := (inferInstance : Decidable (keep cell.region)) | none
  match atCell : s.cellAt cell with
  | some ⟨some (.obj a),_⟩ =>
    let .isTrue away := (inferInstance : Decidable (keep a.region)) | none
    let ⟨o,found⟩ ← (s.objAt a).attach
    match code : o.code, own : o.props.lookup (PropertyKey.str "prototype") with
    | some (.closure f _ _), some (.data (.obj p) _ _ _) =>
      let .isTrue ok := (inferInstance : Decidable (o.proxy = none ∧ f.kind = .classCtor)) | none
      return ⟨a,p,by
        intro w t holds
        constructor
        · simp [readVar,bound,getState,M.bind_apply,holds.cells cell safe,atCell]; rfl
        exact fun call => classParents_ownPrototype call ((holds.heap a away).trans found) ok.1 code ok.2 own⟩
    | _, _ => none
  | _ => none

def build (env : Env) (name : DisplayName) (self : Bool) (ctor : Constructor) (a p : Addr) : M w Val := do
  let (_,c,_) ← derivedClassStart env name (a,some p) ctor
  initSelf env self name.spelling (.obj c)
  return .obj c

theorem buildWorld (w : World) (d : Display) (env : Env) (name : DisplayName) (self : Bool)
    (ctor : Constructor) (a p : Addr) :
    WorldIndependent w d (build env name self ctor a p) (build env name self ctor a p) := by
  simp only [build,derivedClassStart,bind_assoc,pure_bind]
  apply (wi_alloc w _).bind
  intro proto
  apply (wi_alloc w _).bind
  intro c
  apply (wi_initializeObj w _ _).bind
  intro _
  exact (wi_initSelf w _ _ _ _).bind fun _ => wi_pure _ _

theorem localBuild (name : DisplayName) (self : Bool) (ctor : Constructor) (a p : Addr)
    (own : self → ∀ c, env.vars.lookup name.spelling = some c → c.region = r) :
    Local r (fun _ => False) (build env name self ctor a p : M w Val) := by
  simp only [build,derivedClassStart,bind_assoc,pure_bind]
  refine (local_alloc _).bind fun proto ⟨s,t,reg,hit⟩ => ?_
  have home := (alloc_region hit).trans reg
  refine (local_alloc _).bind' fun c => (local_initializeObj home _).bind' fun _ => ?_
  refine Local.bind' ?_ fun _ => local_pure _
  unfold initSelf
  split
  · exact local_initVar (own ‹_›) _
  · exact local_pure _

theorem reduce {x : Name} (name : DisplayName) (self : Bool) (ctor : Constructor)
    {t u z : State w} {inner : Env} {a p : Addr} {v : Val}
    (entered : selfScope env self name.spelling t = .ok inner u)
    (live : readVar inner x u = .ok (.obj a) u)
    (lookup : ∀ call : Call w, classParents call (.obj a) u = .ok (a,some p) u)
    (made : build inner name self ctor a p u = .ok v z) (n : Nat) (k : List Frame) :
    Machine.run (n+5) (.expr env (.derived name self (.var x) [] ctor),k) t =
      Machine.run n (.ret (.val v),k) z := by
  unfold build at made
  rw [M.bind_apply] at made
  cases start : derivedClassStart inner name (a,some p) ctor u with
  | ok tuple mid =>
    obtain ⟨proto,c,closed⟩ := tuple
    rw [start] at made
    change (initSelf inner self name.spelling (.obj c) >>= fun _ => pure (Val.obj c)) mid = _ at made
    rw [M.bind_apply] at made
    cases done : initSelf inner self name.spelling (.obj c) mid with
    | ok _ last =>
      rw [done] at made
      cases made
      change ((Next.over k <$> guarded (do
        let scope ← selfScope env self name.spelling
        pure (.expr scope (.var x), [.derivedParent scope name self [] ctor]))) >>= Machine.run (n+4)) t = _
      simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,entered]
      change Machine.run (n+4) (.expr inner (.var x),.derivedParent inner name self [] ctor :: k) u = _
      rw [Evaluates.named live _ (n+3)]
      change ((Next.over k <$> guarded (do
        let parents ← classParents (Machine.call (n+2)) (.obj a)
        let (pr,b,e) ← derivedClassStart inner name parents ctor
        pure (.members inner pr b [], [.derivedMembers inner name self [] ctor b e]))) >>= Machine.run (n+2)) u = _
      simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,lookup,start]
      change ((Next.over k <$> guarded (do
        give (.val (← derivedClassFinish (hooks w n).expr inner name self [] ctor c closed [])))) >>=
        Machine.run n) mid = _
      have finish : derivedClassFinish (hooks w n).expr inner name self [] ctor c closed [] mid =
          .ok (.obj c) z := by
        change (pure () >>= fun _ => (initSelf inner self name.spelling (.obj c) >>= fun _ =>
          pure () >>= fun _ => pure (Val.obj c)) : M w Val) mid = _
        simp only [pure_bind]
        simp only [M.bind_apply,done]
        rfl
      simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,finish]
      rfl
    | _ => rw [done] at made; cases made
  | _ => rw [start] at made; cases made

def expression {x : Name} (name : DisplayName) (self : Bool) (ctor : Constructor)
    {mid u : State World.probe} {inner : Env} {v : Val}
    (away : keep r) (reg : s.region = r)
    (entered : selfScope env self name.spelling s = .ok inner mid)
    (parent : Parent keep mid inner x)
    (made : build inner name self ctor parent.base parent.proto mid = .ok v u)
    (inside : u.region = r) :
    ReplayOn keep r s (.expr env (.derived name self (.var x) [] ctor)) (.val v) := by
  have own : self → ∀ c, inner.vars.lookup name.spelling = some c → c.region = r := by
    intro h c found
    rw [h] at entered
    obtain ⟨a,bound,region⟩ := selfScope_lookup entered
    rw [bound] at found
    cases found
    exact region.trans reg
  have scope (w : World) (d : Display) :
      selfScope env self name.spelling (linkState w d s) = .ok inner (linkState w d mid) := by
    rw [wi_selfScope w _ _ _ s,entered,transportResult]
  have create (w : World) (d : Display) :
      build inner name self ctor parent.base parent.proto (linkState w d mid) = .ok v (linkState w d u) := by
    rw [buildWorld w d _ _ _ _ _ _ mid,made,transportResult]
  refine ⟨5,u,inside,fun w => selfScope env self name.spelling >>= fun _ =>
    build inner name self ctor parent.base parent.proto >>= fun _ => pure (),
    fun w => (local_selfScope _ _ _).bind' fun _ =>
      (localBuild name self ctor _ _ own).bind' fun _ => local_pure _,?_,?_⟩
  · intro w d
    simp only [M.bind_apply,scope w d,create w d]
    rfl
  intro w d t holds region
  obtain ⟨t',first,kept,ok,same⟩ := MachinePathRecord.advance d away reg (local_selfScope _ _ _)
    (scope w d) holds region
  obtain ⟨z,second,next,home,_⟩ := MachinePathRecord.advance d away same (localBuild name self ctor _ _ own)
    (create w d) kept ok
  refine ⟨z,?_,next,home,?_⟩
  · simp only [M.bind_apply,first,second]; rfl
  exact reduce name self ctor first (parent.live t' kept).1 (parent.live t' kept).2 second

def planOn? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) :
    (u : LinkedUnit) → Option (PlanOn keep s u)
  | (id,.decl kind x (.derived name self (.var y) [] ctor),env) => do
    let .isTrue away := (inferInstance : Decidable (keep (id+1))) | none
    match entry : selfScope env self name.spelling {s with region := id+1} with
    | .ok inner t =>
      let parent ← parent? keep t inner y
      match made : build inner name self ctor parent.base parent.proto t with
      | .ok v u =>
        let .isTrue home := (inferInstance : Decidable (u.region = id+1)) | none
        publish? kind x (expression name self ctor away rfl entry parent made home)
      | _ => none
    | _ => none
  | _ => none

def plan? (peer : Nat) := planOn? (privateRegion peer)

end EsmSplit.Approaches.Operations.MachineDerived
