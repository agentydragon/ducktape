module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.Request.Allocation
public import EsmSplit.CoreJS.Runtime.ClassOps

@[expose] public section

/-! Reachability frames for object, array and class literals. -/

namespace CoreJS

variable {W : World}

theorem descriptorField_safe {A : HeapNode → Prop} {v : Val} (safe : SafeVal A v) :
    ∀ a, a ∈ some v → SafeVal A a := fun _ h => by
  cases h; exact safe

theorem descriptorNone_safe {A : HeapNode → Prop} :
    ∀ a, a ∈ (none : Option Val) → SafeVal A a := fun _ h => by cases h

/-- The computed key changes the display name, not the lexical self scope of the closure. -/
theorem reachFrame_makeClassMethodOf {r R cells A} {f : Func}
    (make : ∀ env, Env.Safe A env → ∀ name, ReachFrame G r R cells A (SafeVal A) (makeFunc env f name : M W Val))
    (env : Env) (safe : Env.Safe A env) (home : Addr) (hh : A (.obj home)) (key : PropertyKey)
    (affix : String) :
    ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val) := by
  have available := safe.setHome (some home) (by simpa using hh)
  cases key with
  | str _ => exact make _ available _
  | symbol id =>
    cases id with
    | wellKnown _ => exact make _ available _
    | registered | fresh => exact reachFrame_unknown r R cells A _ _

theorem reachFrame_makeClassMethod {r R cells A}
    (make : ∀ env, Env.Safe A env → ∀ f name, ReachFrame G r R cells A (SafeVal A) (makeFunc env f name : M W Val))
    (env : Env) (safe : Env.Safe A env) (home : Addr) (hh : A (.obj home)) (key : PropertyKey)
    (affix : String) (f : Func) :
    ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val) :=
  reachFrame_makeClassMethodOf (fun e he => make e he f) env safe home hh key affix

/-- Frame the property actually installed by a method definition. A getter or setter supplies
only its own descriptor slot. The target and the closure's home may differ. -/
theorem defineMethod_frame {r R cells A} (away : Away r R A) (env : Env)
    (target home : Addr) (ht : A (.obj target)) (key : PropertyKey) (enumerable : Bool)
    (kind : Machine.MethodKind) (f : Func)
    (make : ∀ affix, ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val)) :
    ReachFrame G r R cells A (fun _ => True) (Machine.defineMethod env target home key enumerable kind f : M W Unit) := by
  unfold Machine.defineMethod
  apply (make _).bind
  intro value hv
  cases kind <;> apply reachFrame_defineOwn away ht <;>
    first
    | exact ⟨descriptorField_safe hv, descriptorNone_safe, descriptorNone_safe⟩
    | exact ⟨descriptorNone_safe, descriptorField_safe hv, descriptorNone_safe⟩
    | exact ⟨descriptorNone_safe, descriptorNone_safe, descriptorField_safe hv⟩

theorem reachFrame_createData {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a))
    (k : PropertyKey) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (createData a k v : M W Unit) :=
  reachFrame_defineOwn away ha k _
    ⟨descriptorField_safe safe, descriptorNone_safe, descriptorNone_safe⟩

private theorem reachFrame_copySpreadKeys {r R cells A} (away : Away r R A) (call : Call W)
    (getter :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {target source : Addr} (ht : A (.obj target)) (hs : A (.obj source)) (keys : List PropertyKey) :
    ReachFrame G r R cells A (fun _ => True) (copySpreadKeys call target source keys) := by
  induction keys with
  | nil => exact reachFrame_pure r R cells A () trivial
  | cons key rest ih =>
    unfold copySpreadKeys
    apply (reachFrame_readOwnProperty away hs key).bind
    intro current _
    split
    · apply (reachFrame_getFrom away call getter hs (.obj source) (safeVal_obj.2 hs) key).bind
      intro value safe
      exact (reachFrame_createData away ht key value safe).bind fun _ _ => ih
    · exact ih

/-- A spread snapshots keys, then checks each own descriptor in the state left by earlier getters. -/
theorem reachFrame_copySpread {r R cells A} (away : Away r R A) (call : Call W)
    (getter :
      ∀ f base args, SafeVal A f → SafeVal A base → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (call f base args))
    {target : Addr} (ht : A (.obj target)) (excluded : List Name) (source : Val)
    (hs : SafeVal A source) :
    ReachFrame G r R cells A (fun _ => True) (copySpread call target excluded source) := by
  cases source <;> simp only [copySpread]
  case obj a =>
    exact
      (reachFrame_ownKeys away (.obj a) hs).bind fun keys _ =>
        reachFrame_copySpreadKeys away call getter ht (safeVal_obj.1 hs) _
  case str s =>
    apply
      ReachFrame.bind (P := fun _ => True) (Q := fun _ => True) _
        (fun _ _ => reachFrame_pure r R cells A () trivial)
    generalize s.units.zipIdx.filter (fun item => !excluded.contains (toString item.2)) = units
    induction units with
    | nil => exact reachFrame_pure r R cells A () trivial
    | cons c rest ih =>
      simp only [List.forIn_cons]
      apply ReachFrame.bind (P := fun step => step = .yield ())
      · exact
          (reachFrame_createData away ht (toString c.2) (.str (JSString.ofUnits [c.1]))
                (by simp [SafeVal, Val.nodes])).bind
            fun _ _ => reachFrame_pure r R cells A _ rfl
      · intro step h
        subst step
        exact ih
  case host => exact reachFrame_unknown r R cells A _ _
  case error => exact reachFrame_unknown r R cells A _ _
  all_goals exact reachFrame_pure r R cells A () trivial

theorem reachFrame_directProto {r R cells A} (away : Away r R A) {a : Addr}
    (ha : A (.obj a)) (p : Option Addr) (hp : ∀ b ∈ p, A (.obj b)) :
    ReachFrame G r R cells A (fun _ => True)
      (initializeObj a fun o => { o with proto := p } : M W Unit) := by
  refine reachFrame_initializeObj away a ha (fun o => { o with proto := p }) ?_
  intro o node h
  simp only [Obj.nodes, List.mem_append] at h
  rcases h with ((proto | props) | code) | slots
  · obtain ⟨b, hb, rfl⟩ := List.mem_map.mp proto
    exact Or.inr (hp b (Option.mem_toList.mp hb))
  · exact Or.inl (List.mem_append_left _ (List.mem_append_left _ (List.mem_append_right _ props)))
  · exact Or.inl (List.mem_append_left _ (List.mem_append_right _ code))
  · exact Or.inl (List.mem_append_right _ slots)

private theorem reachFrame_constructorLink {r R cells A} (away : Away r R A) (proto c : Addr)
    (hp : A (.obj proto)) (hc : A (.obj c)) :
    ReachFrame G r R cells A (fun _ => True)
      (initializeObj proto fun o =>
          { o with props := [("constructor", .data (.obj c) true false true)] } :
        M W Unit) := by
  apply reachFrame_initializeObj away proto hp
  intro o node hn
  simp [Obj.nodes, Property.nodes, Val.nodes] at hn ⊢
  rcases hn with h | rfl | h | h
  · exact Or.inl (Or.inl h)
  · exact Or.inr hc
  · exact Or.inl (Or.inr (Or.inr (Or.inl h)))
  · exact Or.inl (Or.inr (Or.inr (Or.inr h)))

private theorem reachFrame_constructorCode {r R cells A} (away : Away r R A) (c : Addr)
    (hc : A (.obj c)) (code : Code) (safe : ∀ node ∈ code.nodes, A node) :
    ReachFrame G r R cells A (fun _ => True)
      (modifyObj c fun o => { o with code := some code } : M W Unit) := by
  refine reachFrame_modifyObj away c hc (fun o => { o with code := some code }) ?_ (fun _ _ => rfl) (fun _ _ => ⟨rfl, rfl, rfl, rfl⟩)
  intro o node hn
  simp [Obj.nodes] at hn ⊢
  rcases hn with h | h | h | h
  · exact Or.inl (Or.inl h)
  · exact Or.inl (Or.inr (Or.inl h))
  · exact Or.inr (safe _ h)
  · exact Or.inl (Or.inr (Or.inr (Or.inr h)))

theorem reachFrame_staticInitializers {r R cells A} (away : Away r R A)
    (eval : Expr → M W Val) (framed : ∀ e, ReachFrame G r R cells A (SafeVal A) (eval e)) (c : Addr)
    (hc : A (.obj c)) (plan : List (Option PropertyKey × Expr)) :
    ReachFrame G r R cells A (fun _ => True) (evalStaticInitializers eval c plan) := by
  induction plan with
  | nil => exact reachFrame_pure r R cells A () trivial
  | cons step steps ih =>
    rcases step with ⟨key, init⟩
    apply (framed init).bind
    intro value hv
    cases key with
    | some key => exact (reachFrame_createData away hc key value hv).bind fun _ _ => ih
    | none => exact ih

/-- Link the prototype and constructor, keeping the captured environment for the member frame. -/
theorem baseClassStart_frame {r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (objectRoot : A (.obj objectProto)) (functionRoot : A (.obj functionProto))
    (localEnv : Env) (hlocal : Env.Safe A localEnv) (name : DisplayName) (ctor : Func)
    (members : List ClassMember) : ReachFrame G r R cells A
      (fun t => A (.obj t.1) ∧ A (.obj t.2.1) ∧ Env.Safe A t.2.2) (Machine.baseClassStart (W := W) localEnv name ctor members) := by
  unfold Machine.baseClassStart
  apply (reachFrame_alloc { proto := some objectProto, props := [] } ?_ objects).bind
  · intro proto hp
    let closed := { localEnv with home := some proto }.capture (ctor.free ++ freeMembers members)
    have safeClosed : Env.Safe A closed :=
      Env.Safe.capture (Env.Safe.setHome hlocal (some proto) (by simpa)) _
    have ctorObj :=
      reachFrame_alloc (W := W) (G := G) (cells := cells) (R := R)
        { proto := some functionProto, code := some (.closure ctor closed []),
          props :=
            [("length", .data (.num (Float.ofNat ctor.length)) false false true),
              ("name", name.property),
              ("prototype", .data (.obj proto) false false false)] }
        (by
          intro node h
          cases name <;> simp [Obj.nodes, DisplayName.property, Property.nodes, Val.nodes, Code.nodes] at h
          all_goals
            rcases h with rfl | rfl | capture
            · exact functionRoot
            · exact hp
            · exact safeClosed node capture)
        objects
    apply ctorObj.bind
    intro c hc
    apply (reachFrame_constructorLink away proto c hp hc).bind
    intro _ _
    exact reachFrame_pure r R cells A _ ⟨hp, hc, safeClosed⟩
  · simpa [Obj.nodes] using objectRoot

theorem baseClassFinish_frame {r R cells A} (away : Away r R A) (eval : Env → Expr → M W Val)
    (localEnv : Env) (hlocal : Env.Safe A localEnv) (name : DisplayName) (self : Bool)
    (ctor : Func) (members : List ClassMember) (c : Addr) (hc : A (.obj c)) (closed : Env)
    (safeClosed : Env.Safe A closed) (keys : List (Bool × PropertyKey))
    (static : ReachFrame G r R cells A (fun _ => True) (evalStaticInitializers
      (eval {localEnv with this := .obj c, home := some c}) c (staticInitializers members keys))) :
    ReachFrame G r R cells A (SafeVal A) (Machine.baseClassFinish eval localEnv name self ctor members c closed keys) := by
  unfold Machine.baseClassFinish
  let fields := keys.zip (fieldInits members)
  let perInstance :=
    fields.filterMap fun ((static, k), init) => if static then none else some (k, init)
  apply (reachFrame_constructorCode away c hc (.closure ctor closed perInstance) safeClosed).bind
  intro _ _
  apply (reachFrame_initSelf away localEnv self name.spelling (.obj c) hlocal (safeVal_obj.2 hc)).bind
  intro _ _
  exact static.bind fun _ _ => reachFrame_pure r R cells A (Val.obj c) (safeVal_obj.2 hc)

theorem classAfterScope_frame {r R cells A} (eval : Env → Expr → M W Val)
    (install : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (localEnv : Env) (hlocal : Env.Safe A localEnv)
    (name : DisplayName) (self : Bool) (ctor : Func) (members : List ClassMember)
    (evalMemberList :
      ∀ proto c, A (.obj proto) → A (.obj c) →
        ReachFrame G r R cells A (fun _ => True) (install localEnv proto c members : M W _))
    (static : ∀ c keys (ctorEnv : Env), (∀ node ∈ ctorEnv.nodes, A node) → A (.obj c) →
      ReachFrame G r R cells A (fun _ => True)
        (evalStaticInitializers (eval ctorEnv) c (staticInitializers members keys) : M W Unit)) :
    ReachFrame G r R cells A (SafeVal A)
      (buildBaseClass eval install localEnv name self ctor members : M W Val) := by
  have phases : ReachFrame G r R cells A (SafeVal A)
      (do
        let (proto, c, closed) ← Machine.baseClassStart localEnv name ctor members
        let keys ← install localEnv proto c members
        Machine.baseClassFinish eval localEnv name self ctor members c closed keys) := by
    apply (baseClassStart_frame away objects objectRoot functionRoot localEnv hlocal name ctor members).bind
    rintro ⟨proto, c, closed⟩ ⟨hp, hc, hclosed⟩
    apply (evalMemberList proto c hp hc).bind
    intro keys _
    apply baseClassFinish_frame away eval localEnv hlocal name self ctor members c hc closed hclosed keys
    exact static c keys _ (Env.Safe.setHome (Env.Safe.setThis hlocal (safeVal_obj.2 hc)) _ (by simpa)) hc
  simpa only [buildBaseClass, Machine.baseClassStart, Machine.baseClassFinish, bind_assoc, pure_bind] using phases

private theorem reachFrame_classParentsNonNull {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (root : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (base : Val)
    (safe : SafeVal A base) :
    ReachFrame G r R cells A (fun p => A (.obj p.1) ∧ ∀ a ∈ p.2, A (.obj a))
      (classParentsNonNull call base) := by
  unfold classParentsNonNull
  apply (reachFrame_isConstructor away base safe).bind
  intro succeeds _
  cases succeeds
  · exact reachFrame_typeError _
  · apply (reachFrame_getProp away call framed root arrayRoot intrinsic base (.str "prototype") safe).bind
    intro proto hproto
    let coerceParent : Val → M W (Option Addr)
      | .null => pure none
      | .obj a => pure (some a)
      | .host _ => unknown "host superclass prototype"
      | _ => throwErr .type "superclass prototype is not an object or null"
    have parent : ReachFrame G r R cells A (fun p => ∀ a ∈ p, A (.obj a)) (coerceParent proto) := by
      cases proto
      case null => exact reachFrame_pure r R cells A none (fun _ hn => by cases hn)
      case obj a =>
        exact
          reachFrame_pure r R cells A (some a)
            (fun _ hm => by
              cases hm; exact safeVal_obj.1 hproto)
      case host name => exact reachFrame_unknown r R cells A _ _
      all_goals exact reachFrame_typeError _
    have finishFrame (pp : Option Addr) (hp : ∀ a ∈ pp, A (.obj a)) :
      ReachFrame G r R cells A (fun p => A (.obj p.1) ∧ ∀ a ∈ p.2, A (.obj a)) (finishClassParents (W := W) base pp) := by
      cases base <;> simp only [finishClassParents]
      case obj a => exact reachFrame_pure r R cells A (a, pp) ⟨safeVal_obj.1 safe, hp⟩
      case host name =>
        repeat' first
          | exact reachFrame_pure r R cells A _ ⟨intrinsic _, hp⟩
          | exact reachFrame_unknown r R cells A _ _
          | split
      all_goals exact reachFrame_unknown r R cells A _ _
    cases proto <;> exact parent.bind finishFrame

theorem reachFrame_classParents {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (functionRoot : A (.obj functionProto)) (base : Val) (safe : SafeVal A base) :
    ReachFrame G r R cells A (fun p => A (.obj p.1) ∧ ∀ a ∈ p.2, A (.obj a))
      (classParents call base) := by
  have nonNull := reachFrame_classParentsNonNull away call framed objectRoot arrayRoot intrinsic base safe
  cases base
  case null =>
    exact
      reachFrame_pure r R cells A (functionProto, (none : Option Addr))
        ⟨functionRoot, fun _ h => by cases h⟩
  all_goals exact nonNull

private theorem derivedCtorCode_safe {A : HeapNode → Prop} {env : Env}
    (safe : Env.Safe A env) (ctor : Option (List Stmt × SuperCall × Func))
    (fields : List (PropertyKey × Expr)) :
    ∀ node ∈ (derivedCtorCode env ctor fields).1.nodes, A node := by
  cases ctor with
  | none =>
    cases fields with
    | nil => simp [derivedCtorCode, Code.nodes]
    | cons f fs => exact safe.capture _
  | some parts =>
    rcases parts with ⟨before, args, body⟩
    exact safe.capture _

theorem derivedClassStart_frame {r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (env : Env) (safe : Env.Safe A env)
    (name : DisplayName) (parents : Addr × Option Addr) (ctor : Option (List Stmt × SuperCall × Func))
    (guard : A (.obj parents.1) ∧ ∀ a ∈ parents.2, A (.obj a)) : ReachFrame G r R cells A
      (fun t => A (.obj t.1) ∧ A (.obj t.2.1) ∧ Env.Safe A t.2.2) (Machine.derivedClassStart (W := W) env name parents ctor) := by
  unfold Machine.derivedClassStart
  apply (reachFrame_alloc _ ?_ objects).bind
  · intro proto hp
    have ctorSafe := safe.setHome (some proto) (by simpa)
    apply (reachFrame_alloc _ ?_ objects).bind
    · intro c hc
      apply (reachFrame_constructorLink away proto c hp hc).bind
      intro _ _
      exact reachFrame_pure r R cells A _ ⟨hp, hc, ctorSafe⟩
    · intro node h
      cases name <;> simp [Obj.nodes, DisplayName.property, Property.nodes, Val.nodes] at h
      all_goals
        rcases h with rfl | rfl | capture
        · exact guard.1
        · exact hp
        · exact derivedCtorCode_safe ctorSafe ctor [] node (by simpa [derivedCtorCode] using capture)
  · intro node h
    simp [Obj.nodes] at h
    obtain ⟨p, hp, rfl⟩ := h
    exact guard.2 p hp

theorem derivedClassFinish_frame {r R cells A} (away : Away r R A) (env : Env) (safe : Env.Safe A env)
    (name : DisplayName) (self : Bool) (members : List ClassMember) (ctor : Option (List Stmt × SuperCall × Func))
    (c : Addr) (hc : A (.obj c)) (ctorEnv : Env) (ctorSafe : Env.Safe A ctorEnv)
    (keys : List (Bool × PropertyKey)) (initStatic : M W Unit)
    (staticFramed : ReachFrame G r R cells A (fun _ => True) initStatic) :
    ReachFrame G r R cells A (SafeVal A) (finishDerivedMembers env name self members ctor c ctorEnv keys initStatic) := by
  unfold finishDerivedMembers
  dsimp only
  have done :=
    (reachFrame_initSelf (W := W) (G := G) away env self name.spelling (.obj c) safe (safeVal_obj.2 hc)).bind
      fun _ _ =>
      staticFramed.bind fun _ _ =>
        reachFrame_pure r R cells A (Val.obj c) (safeVal_obj.2 hc)
  split
  · exact done
  · exact
      (reachFrame_constructorCode away c hc _ (derivedCtorCode_safe ctorSafe ctor _)).bind
        fun _ _ => done

theorem reachFrame_finishDerived {r R cells A} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (env : Env)
    (safe : Env.Safe A env) (name : DisplayName) (self : Bool) (members : List ClassMember)
    (parents : Addr × Option Addr) (ctor : Option (List Stmt × SuperCall × Func))
    (guard : A (.obj parents.1) ∧ ∀ a ∈ parents.2, A (.obj a))
    (runMembers : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (framed :
      ∀ proto c,
        A (.obj proto) →
          A (.obj c) → ReachFrame G r R cells A (fun _ => True) (runMembers env proto c members))
    (initStatic : Addr → List (Bool × PropertyKey) → M W Unit)
    (staticFramed :
      ∀ c keys, A (.obj c) → ReachFrame G r R cells A (fun _ => True) (initStatic c keys)) :
    ReachFrame G r R cells A (SafeVal A)
      (finishDerived runMembers env name self members parents ctor initStatic) := by
  have phases : ReachFrame G r R cells A (SafeVal A)
      (do
        let (proto, c, ctorEnv) ← Machine.derivedClassStart env name parents ctor
        let keys ← runMembers env proto c members
        finishDerivedMembers env name self members ctor c ctorEnv keys (initStatic c keys)) := by
    apply (derivedClassStart_frame away objects env safe name parents ctor guard).bind
    rintro ⟨proto, c, ctorEnv⟩ ⟨hp, hc, henv⟩
    apply (framed proto c hp hc).bind
    intro keys _
    exact derivedClassFinish_frame away env safe name self members ctor c hc ctorEnv henv keys _ (staticFramed c keys hc)
  simpa only [finishDerived, Machine.derivedClassStart, bind_assoc, pure_bind] using phases

end CoreJS

end
