module

public import Operations.MachineScopeCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns Immediate resumeRead)

variable {w : World} {k l : List Frame} {e e' : Env} {ms : List ClassMember}

/-- ClassElementEvaluation (#sec-runtime-semantics-classelementevaluation).
Computed names execute now. Only static fields also execute their initializer
now; instance initializers and method bodies are captured for later. -/
def Element : ClassMember → Prop
  | .method _ key _ | .getter _ key _ | .setter _ key _ => Scoped key
  | .field static key init => Scoped key ∧ (static = true → Scoped init)
  | .staticBlock _ => True

inductive Elements : List ClassMember → Prop where
  | nil : Elements []
  | cons {m ms} : Element m → Elements ms → Elements (m :: ms)

private theorem Elements.staticPlan (ok : Elements ms) (keys : List (Bool × PropertyKey))
    (step : Option PropertyKey × Expr) (mem : step ∈ staticInitializers ms keys) :
    Scoped step.2 := by
  induction ok generalizing keys with
  | nil => simp [staticInitializers] at mem
  | @cons m ms head _ ih =>
    cases m with
    | method | getter | setter => exact ih keys mem
    | staticBlock f =>
      rcases List.mem_cons.mp mem with rfl | tail
      · refine Scoped.call (f := .func f) ?_ .nil
        intro w e e' agree k l ret
        exact Immediate.eval (.inlineFunc agree) ret
      · exact ih keys tail
    | field static key init =>
      cases keys with
      | nil => exact ih [] mem
      | cons k ks =>
        rcases k with ⟨_, name⟩
        cases static
        · exact ih ks mem
        · rcases List.mem_cons.mp mem with rfl | tail
          · exact head.2 rfl
          · exact ih ks tail

private theorem staticEffects (ok : Elements ms) (agree : Agree (freeMembers ms) e e')
    (n : Nat) (c : Addr) (keys : List (Bool × PropertyKey)) :
    (evalStaticInitializers (evaluate n {e with this := .obj c, home := some c})
      c (staticInitializers ms keys) : M w Unit) =
    evalStaticInitializers (evaluate n {e' with this := .obj c, home := some c})
      c (staticInitializers ms keys) := by
  apply evalStaticInitializers_eq
  intro step mem
  have same := ((agree.withThis (.obj c)).withHome (some c)).mono
    (staticInitializers_free ms keys step mem)
  exact M.bind_congr (ok.staticPlan keys step mem same ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n)
    (fun _ => rfl)

private structure Keys (w : World) (k l : List Frame) : Prop where
  done : ∀ n ks, (Machine.run true n (.ret (.keys ks), k) : M w Ret) =
    Machine.run true n (.ret (.keys ks), l)
  raised : ∀ n v, (Machine.run true n (.raise v, k) : M w Ret) =
    Machine.run true n (.raise v, l)

private theorem Keys.cons (ret : Keys w k l) (field : Option (Bool × PropertyKey)) :
    Keys w (.membersCons field :: k) (.membersCons field :: l) := by
  constructor
  · intro n ks
    cases n with
    | zero => rfl
    | succ n => exact ret.done n (field.toList ++ ks)
  · intro n t
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n t

private theorem visit (ok : Elements ms) (agree : Agree (freeMembers ms) e e')
    (proto c : Addr) (ret : Keys w k l) (n : Nat) :
    (Machine.run true n (.members e proto c ms, k) : M w Ret) =
      Machine.run true n (.members e' proto c ms, l) := by
  induction ok generalizing k l n with
  | nil =>
    cases n with
    | zero => rfl
    | succ n => exact ret.done n []
  | @cons m ms head _ ih =>
    cases n with
    | zero => rfl
    | succ n =>
      have tail (field) := ih (agree.mono fun x hx => List.mem_append_right _ hx) (ret.cons field)
      have h : Agree m.free e e' := agree.mono fun x hx => List.mem_append_left _ hx
      have keyRet : Returns w (.memberKey e proto c m ms :: k) (.memberKey e' proto c m ms :: l) := by
        constructor
        · intro r v
          cases r with
          | zero => rfl
          | succ r =>
            change advance k r (resume (hooks w r) (.val v) (.memberKey e proto c m ms)) =
              advance l r (resume (hooks w r) (.val v) (.memberKey e' proto c m ms))
            simp only [resume, Ret.val?, pure_bind]
            refine advanceBind (ret.raised r) rfl fun key => ?_
            cases m with
            | field static _ _ => exact tail (some (static, key)) r
            | staticBlock =>
              refine advanceBind (ret.raised r) rfl ?_
              exact fun field => tail field r
            | method _ _ f | getter _ _ f | setter _ _ f =>
              have body : Agree f.free e e' := h.mono fun x hx => List.mem_append_right _ hx
              simp only [makeClassMethod_agree body]
              refine advanceBind (ret.raised r) rfl fun _ => ?_
              refine advanceBind (ret.raised r) rfl fun _ => ?_
              exact tail none r
        · intro r v
          cases r with
          | zero => rfl
          | succ r => exact ret.raised r v
      cases m with
      | staticBlock => exact tail none n
      | method _ key _ | getter _ key _ | setter _ key _ =>
        exact (show Scoped key from head) (h.mono fun x hx => List.mem_append_left _ hx) keyRet n
      | field _ key _ =>
        exact head.1 (h.mono fun x hx => List.mem_append_left _ hx) keyRet n

private theorem classScope (name : DisplayName) (self : Bool) (names : List Name)
    (agree : Agree (names.filter fun x => !(self && x == name.spelling)) e e')
    (n : Nat) {f g : Env → M w Next}
    (next : ∀ a b, Agree names a b →
      (self = true → a.vars.lookup name.spelling = b.vars.lookup name.spelling) →
      advance k n (f a) = advance l n (g b)) :
    advance k n (selfScope e self name.spelling >>= f) =
      advance l n (selfScope e' self name.spelling >>= g) := by
  have push (env : Env) (stack : List Frame) (act : Env → M w Next) :
      advance stack n (selfScope env self name.spelling >>= act) =
        (selfScope env self name.spelling >>= fun a => advance stack n (act a)) := by
    cases self with
    | false => rfl
    | true =>
      funext s
      simp only [advance, guarded, attempt, map_eq_pure_bind, selfScope, ite_true, declare, newCells,
        newCell, M.bind_apply]
      cases s.cells[s.region]? <;> rfl
  rw [push, push]
  refine selfScope_congr (N' := (if self then [name.spelling] else []) ++ names)
    self name.spelling agree (fun x hx => ?_) fun a b h =>
      next a b (h.mono fun _ h => List.mem_append_right _ h)
        (fun hs => h.vars name.spelling (by simp [hs]))
  rcases List.mem_append.mp hx with hx | hx
  · cases self <;> simp at hx
    exact Or.inr ⟨rfl, hx⟩
  · by_cases localName : self = true ∧ x = name.spelling
    · exact Or.inr localName
    · exact Or.inl (List.mem_filter.mpr ⟨hx, by cases self <;> simp_all⟩)

/-- ClassDefinitionEvaluation (#sec-runtime-semantics-classdefinitionevaluation)
without heritage. The prototype becomes the constructor's home object.
The inner name is initialized only after all computed keys. -/
theorem Scoped.cls (name : DisplayName) (self : Bool) (ctor : Func) (ok : Elements ms) :
    Scoped (.cls name self ctor ms) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    change advance k n (enter (hooks w n) (.expr e (.cls name self ctor ms))) =
      advance l n (enter (hooks w n) (.expr e' (.cls name self ctor ms)))
    simp only [enter]
    refine classScope name self (ctor.free ++ freeMembers ms) agree n fun a b h own => ?_
    have members : Agree (freeMembers ms) a b := h.mono fun _ hx => List.mem_append_right _ hx
    refine advanceBind (ret.raised n) ?_ fun ⟨proto, c, closed⟩ => ?_
    · unfold baseClassStart
      refine M.bind_congr rfl fun p => ?_
      simp only [capture_agree (h.withHome (some p))]
    · apply visit ok members proto c _ n
      constructor
      · intro r keys
        cases r with
        | zero => rfl
        | succ r =>
          have same : (baseClassFinish (evaluate r) a name self ctor ms c closed keys : M w Val) =
              baseClassFinish (evaluate r) b name self ctor ms c closed keys := by
            unfold baseClassFinish
            simp only [initSelf_agree self (.obj c) own, staticEffects ok members]
          exact advanceBind (a := baseClassFinish (evaluate r) a name self ctor ms c closed keys)
            (f := fun v => give (.val v)) (g := fun v => give (.val v))
            (ret.raised r) same (ret.value r)
      · intro r v
        cases r with
        | zero => rfl
        | succ r => exact ret.raised r v

/-- ClassDefinitionEvaluation with heritage. Evaluate the superclass in
the inner scope, then use the machine's classParents (IsConstructor and
Get of "prototype") before allocation, preserving effects and throws. -/
theorem Scoped.derived (name : DisplayName) (self : Bool) {parent : Expr}
    (heritage : Scoped parent) (ok : Elements ms) (ctor : Option (List Stmt × SuperCall × Func)) :
    Scoped (.derived name self parent ms ctor) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    change advance k n (enter (hooks w n) (.expr e (.derived name self parent ms ctor))) =
      advance l n (enter (hooks w n) (.expr e' (.derived name self parent ms ctor)))
    simp only [enter]
    refine classScope name self ((parent.free ++ freeMembers ms) ++ derivedCtorFree ctor)
      agree n fun a b h own => ?_
    have members : Agree (freeMembers ms) a b :=
      h.mono fun _ hx => List.mem_append_left _ (List.mem_append_right _ hx)
    have code := derivedCtorCode_agree (members := ms) (ctor := ctor)
      (h.mono fun x hx => by
        rcases List.mem_append.mp hx with hc | hm
        · exact List.mem_append_right _ hc
        · exact List.mem_append_left _ (List.mem_append_right _ hm))
    apply heritage (h.mono fun _ hx => List.mem_append_left _ (List.mem_append_left _ hx))
      (k := .derivedParent a name self ms ctor :: k) (l := .derivedParent b name self ms ctor :: l) _ n
    constructor
    · intro r base
      cases r with
      | zero => rfl
      | succ r =>
        change advance k r (resume (hooks w r) (.val base) (.derivedParent a name self ms ctor)) =
          advance l r (resume (hooks w r) (.val base) (.derivedParent b name self ms ctor))
        simp only [resume, Ret.val?, pure_bind, derivedClassStart, bind_assoc]
        refine advanceBind (ret.raised r) rfl fun parents => ?_
        refine advanceBind (ret.raised r) rfl fun proto => ?_
        rw [code proto [] (by simp)]
        refine advanceBind (ret.raised r) rfl fun c => ?_
        refine advanceBind (ret.raised r) rfl fun _ => ?_
        apply visit ok members proto c
          (k := .derivedMembers a name self ms ctor c {a with home := some proto} :: k)
          (l := .derivedMembers b name self ms ctor c {b with home := some proto} :: l) _ r
        constructor
        · intro m keys
          cases m with
          | zero => rfl
          | succ m =>
            have same : (derivedClassFinish (evaluate m) a name self ms ctor c
                {a with home := some proto} keys : M w Val) =
                derivedClassFinish (evaluate m) b name self ms ctor c {b with home := some proto} keys := by
              unfold derivedClassFinish
              simp only [code proto _ (instanceFields_free ms keys), initSelf_agree self (.obj c) own,
                staticEffects ok members]
            exact advanceBind (a := derivedClassFinish (evaluate m) a name self ms ctor c
                {a with home := some proto} keys) (f := fun v => give (.val v))
              (g := fun v => give (.val v)) (ret.raised m) same (ret.value m)
        · intro m v
          cases m with
          | zero => rfl
          | succ m => exact ret.raised m v
    · intro r v
      cases r with
      | zero => rfl
      | succ r => exact ret.raised r v

end EsmSplit.Approaches.Operations.MachineScope

end
