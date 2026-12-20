module

public import Operations.Machine.Scope.Statements

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine

/- BindingInitialization (#sec-runtime-semantics-bindinginitialization) in the
CoreJS subset: resolved names, object fields, arrays with elisions and rest,
and defaults. The existing expression checker must justify the initializer,
every computed key and every default. A binding returns unit, not a value. -/
structure ReturnsUnit (w : World) (k l : List Frame) : Prop where
  done : ∀ n, (Machine.run n (.ret .unit, k) : M w Ret) = Machine.run n (.ret .unit, l)
  raised : ∀ n v, (Machine.run n (.raise v, k) : M w Ret) = Machine.run n (.raise v, l)

def ScopedBinding (p : BindingPattern) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree p.free e e' → ∀ {k l}, ReturnsUnit w k l →
    ∀ kind v n, (Machine.run n (.bind e kind p v, k) : M w Ret) =
      Machine.run n (.bind e' kind p v, l)

variable {p : BindingPattern} {a : Expr}

/-- The continuation of a binding can start another loop iteration.
It only needs to agree at the remaining step bounds. -/
theorem ScopedBinding.bounded {w : World} {e e' : Env} {k l : List Frame}
    (scope : ScopedBinding p) (agree : Agree p.free e e') (kind : DeclKind) (v : Val) (n : Nat)
    (done : ∀ m ≤ n, (Machine.run m (.ret .unit, k) : M w Ret) = Machine.run m (.ret .unit, l))
    (raised : ∀ m ≤ n, ∀ err, (Machine.run m (.raise err, k) : M w Ret) =
      Machine.run m (.raise err, l)) :
    (Machine.run n (.bind e kind p v, k) : M w Ret) = Machine.run n (.bind e' kind p v, l) := by
  refine (scope agree (k := k) (l := k) ⟨fun _ => rfl, fun _ _ => rfl⟩ kind v n).trans ?_
  apply ResultKind.unit.bounded (.bind e' kind p v) n _ (fun m hm _ => done m hm) raised
  intro i j ret err
  exact scope (e := e') (e' := e') ⟨rfl, rfl, fun _ _ => rfl⟩ ⟨fun m => ret m (), err⟩ kind v n

theorem ScopedBinding.name (x : Name) : ScopedBinding (.name x) := by
  intro w e e' agree k l ret kind v n
  cases n with
  | zero => rfl
  | succ n =>
    have same := agree.vars x (by simp [BindingPattern.free])
    change advance k n (enter (hooks w n) (.bind e kind (.name x) v)) =
      advance l n (enter (hooks w n) (.bind e' kind (.name x) v))
    simp only [enter, writeVar_agree same, initVar_agree same]
    split <;> exact advanceBind (ret.raised n) rfl fun _ => ret.done n

theorem ScopedBinding.defaultValue (target : ScopedBinding p) (init : Scoped a) :
    ScopedBinding (.defaultValue p a) := by
  intro w e e' agree k l ret kind v n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [BindingPattern.free] at agree
    have bind := target (agree.mono fun x hx => List.mem_append_left _ hx) ret kind
    cases v with
    | undef =>
      apply init (agree.mono fun x hx => List.mem_append_right _ hx)
        (k := .bindDefault e kind p :: k) (l := .bindDefault e' kind p :: l) _ n
      constructor
      · intro m value
        cases m with
        | zero => rfl
        | succ m => exact bind value m
      · intro m err
        cases m with
        | zero => rfl
        | succ m => exact ret.raised m err
    | _ => exact bind _ n

def ScopedProperties (ps : List (Expr × BindingPattern)) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree (freeObjectBindings ps) e e' → ∀ {k l}, ReturnsUnit w k l →
    ∀ kind v n, (Machine.run n (.bindProps e kind ps v, k) : M w Ret) =
      Machine.run n (.bindProps e' kind ps v, l)

theorem ScopedProperties.nil : ScopedProperties [] := by
  intro w e e' _ k l ret kind v n
  cases n with
  | zero => rfl
  | succ n => exact ret.done n

/-- KeyedBindingInitialization (#sec-runtime-semantics-keyedbindinginitialization).
The actual Get runs once per field and its resulting store feeds the nested pattern. -/
theorem ScopedProperties.cons {ps} (key : Scoped a) (field : ScopedBinding p) (tail : ScopedProperties ps) :
    ScopedProperties ((a, p) :: ps) := by
  intro w e e' agree k l ret kind v n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [freeObjectBindings] at agree
    have next : ReturnsUnit w (.bindPropsRest e kind ps v :: k) (.bindPropsRest e' kind ps v :: l) := by
      constructor
      · intro m
        cases m with
        | zero => rfl
        | succ m => exact tail (agree.mono fun x hx => List.mem_append_right _ hx) ret kind v m
      · intro m err
        cases m with
        | zero => rfl
        | succ m => exact ret.raised m err
    apply key (agree.mono fun x hx => by simp [hx])
      (k := .bindPropKey e kind p ps v :: k) (l := .bindPropKey e' kind p ps v :: l) _ n
    constructor
    · intro m prop
      cases m with
      | zero => rfl
      | succ m =>
        change advance k m (resume (hooks w m) (.val prop) (.bindPropKey e kind p ps v)) =
          advance l m (resume (hooks w m) (.val prop) (.bindPropKey e' kind p ps v))
        simp only [resume, Ret.val?, pure_bind]
        exact advanceBind (ret.raised m) rfl fun value =>
          field (agree.mono fun x hx => by simp [hx]) next kind value m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

theorem ScopedBinding.object {ps} (fields : ScopedProperties ps) : ScopedBinding (.object ps) := by
  intro w e e' agree k l ret kind v n
  cases n with
  | zero => rfl
  | succ n =>
    cases v with
    | undef | null => exact ret.raised n _
    | _ => exact fields agree ret kind _ n

def ScopedRest (rest : Option BindingPattern) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree (match rest with | none => [] | some p => p.free) e e' →
    ∀ {k l}, ReturnsUnit w k l → ∀ kind cursor n,
    (Machine.run n (.bindRest e kind cursor rest, k) : M w Ret) =
      Machine.run n (.bindRest e' kind cursor rest, l)

theorem ScopedRest.close : ScopedRest none := by
  intro w e e' _ k l ret kind cursor n
  cases n with
  | zero => rfl
  | succ n =>
    cases cursor with
    | none => exact ret.done n
    | some cursor =>
      change advance k n (enter (hooks w n) (.bindRest e kind (some cursor) none)) =
        advance l n (enter (hooks w n) (.bindRest e' kind (some cursor) none))
      simp only [enter]
      refine advanceBind (ret.raised n) rfl fun _ => ?_
      exact ret.done n

theorem ScopedRest.collect (target : ScopedBinding p) : ScopedRest (some p) := by
  intro w e e' agree k l ret kind cursor n
  cases n with
  | zero => rfl
  | succ n =>
    change advance k n (enter (hooks w n) (.bindRest e kind cursor (some p))) =
      advance l n (enter (hooks w n) (.bindRest e' kind cursor (some p)))
    simp only [enter]
    refine advanceBind (ret.raised n) rfl fun vs => ?_
    exact advanceBind (ret.raised n) rfl fun addr => target agree ret kind (.obj addr) n

def ScopedElements (es : List (Option BindingPattern)) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree (freeArrayBindings es) e e' →
    ∀ {rest}, ScopedRest rest → Agree (match rest with | none => [] | some p => p.free) e e' →
    ∀ {k l}, ReturnsUnit w k l → ∀ kind cursor n,
    (Machine.run n (.bindElems e kind es cursor rest, k) : M w Ret) =
      Machine.run n (.bindElems e' kind es cursor rest, l)

theorem ScopedElements.nil : ScopedElements [] := by
  intro w e e' _ rest last scope k l ret kind cursor n
  cases n with
  | zero => rfl
  | succ n => exact last scope ret kind cursor n

/-- IteratorBindingInitialization (#sec-runtime-semantics-iteratorbindinginitialization).
Elision advances without reading the value. For nested bindings preserve the
post-step cursor, including IteratorClose (#sec-iteratorclose) on unwind. -/
theorem ScopedElements.cons {item : Option BindingPattern} {es}
    (head : ∀ p, item = some p → ScopedBinding p) (tail : ScopedElements es) :
    ScopedElements (item :: es) := by
  intro w e e' agree rest last scope k l ret kind cursor n
  cases n with
  | zero => rfl
  | succ n =>
    change advance k n (enter (hooks w n) (.bindElems e kind (item :: es) cursor rest)) =
      advance l n (enter (hooks w n) (.bindElems e' kind (item :: es) cursor rest))
    simp only [enter]
    refine advanceBind (ret.raised n) rfl fun result => ?_
    cases item with
    | none => exact tail agree last scope ret kind (result.map Prod.snd) n
    | some p =>
      simp only [freeArrayBindings] at agree
      let next := result.map Prod.snd
      have guard : ReturnsUnit w (.bindElemGuard e kind es next rest :: k)
          (.bindElemGuard e' kind es next rest :: l) := by
        constructor
        · intro m
          cases m with
          | zero => rfl
          | succ m => exact tail (agree.mono fun x hx => List.mem_append_right _ hx) last scope ret kind next m
        · intro m err
          cases m with
          | zero => rfl
          | succ m =>
            change advance k m (unwind (hooks w m) err (.bindElemGuard e kind es next rest)) =
              advance l m (unwind (hooks w m) err (.bindElemGuard e' kind es next rest))
            cases next with
            | none => exact ret.raised m err
            | some c =>
              simp only [unwind]
              exact advanceBind (ret.raised m) rfl fun cursor => last scope ret kind cursor m
      exact head p rfl (agree.mono fun x hx => List.mem_append_left _ hx) guard kind
        ((result.map Prod.fst).getD .undef) n

theorem ScopedBinding.array {es rest} (elements : ScopedElements es) (last : ScopedRest rest) :
    ScopedBinding (.array es rest) := by
  intro w e e' agree k l ret kind v n
  cases n with
  | zero => rfl
  | succ n =>
    change advance k n (enter (hooks w n) (.bind e kind (.array es rest) v)) =
      advance l n (enter (hooks w n) (.bind e' kind (.array es rest) v))
    simp only [enter]
    refine advanceBind (ret.raised n) rfl fun cursor =>
      elements (agree.mono ?_) last (agree.mono ?_) ret kind (some cursor) n
    · intro x hx
      cases rest <;> simp [BindingPattern.free, hx]
    · intro x hx
      cases rest <;> simp_all only [BindingPattern.free, List.mem_nil_iff, List.mem_append, or_true]

theorem ScopedStmt.bind (kind : DeclKind) (pattern : ScopedBinding p) (operand : Scoped a) :
    ScopedStmt (.bind kind p a) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [Stmt.free] at agree
    apply operand (agree.mono fun x hx => List.mem_append_right _ hx)
      (k := .bindStmt e kind p :: k) (l := .bindStmt e' kind p :: l) _ n
    constructor
    · intro m v
      cases m with
      | zero => rfl
      | succ m =>
        apply pattern (agree.mono fun x hx => List.mem_append_left _ hx)
          (k := .unitNormal :: k) (l := .unitNormal :: l) _ kind v m
        constructor
        · intro r
          cases r with
          | zero => rfl
          | succ r => exact ret.flow r .normal
        · intro r err
          cases r with
          | zero => rfl
          | succ r => exact ret.raised r err
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

end EsmSplit.Approaches.Operations.MachineScope

end
