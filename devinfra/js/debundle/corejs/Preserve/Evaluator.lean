module

public import CoreJS.Preserve.Dispatch
public import CoreJS.Machine.AsyncPrefix
public import CoreJS.Machine.CallDispatch
public import CoreJS.Machine.ConstructDispatch
public import CoreJS.Machine.Iterator
public import CoreJS.Runtime.AsyncOps
public import CoreJS.Runtime.ClassOps
public import CoreJS.Runtime.FunctionOps
public import CoreJS.Runtime.HostCall.Conversation

public section

/-! # `Keeps` for functions, classes, iterators and conversations -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

/-! ## Runtime.FunctionOps -/

@[grind ←] theorem visible_arrayObject {values : List Val} (zero : V 0) (h : Visible V values) :
    Visible V (arrayObject values) := by
  have := visible_arrayElements (property := fun (v, i) => (.str (toString i), .data v true true true)) h
    fun _ h => by simpa using h.1
  simp_all [arrayObject, arrayProto.region_zero]

@[grind ←] private theorem visible_strictArgumentsObject {values : List Val} (zero : V 0) (h : Visible V values) :
    Visible V (strictArgumentsObject values) := by
  have := visible_arrayElements (property := fun (v, i) => (.str (toString i), .data v true true true)) h
    fun _ h => by simpa using h.1
  simp_all [strictArgumentsObject, objectProto.region_zero]

@[grind ←] private theorem visible_fixedParameterBindings {names : List Name} {args : List Val}
    (h : Visible V args) : Visible V (fixedParameterBindings names args) :=
  .map fun _ _ => by simpa using h.listGetD (by simp)

@[grind ←] private theorem visible_newTargetBindings {f : Func} {v : Val} (h : Visible V v) :
    Visible V (newTargetBindings f v) := by
  unfold newTargetBindings
  split <;> simp [h]

@[grind ←] private theorem visible_boundCells {s : State W} {env : Env} {names : List Name} (inv : Visible V s)
    (h : Visible V env) : Visible V (boundCells s env names) :=
  .filterMap fun x _ entry found => by
    cases bound : env.vars.lookup x with
    | none => simp [bound] at found
    | some a =>
      cases stored : s.cellAt a with
      | none => simp [bound, stored] at found
      | some b =>
        simp only [bound, stored, Option.bind_eq_bind, Option.bind_some, Option.pure_def] at found
        cases found
        exact ⟨Plain.visible V x, inv.cells a (h.vars.lookup a bound) b stored⟩

theorem initClosures.keeps {code part : Nat} {cells : List (Option Addr)} {env : Env} {decls : List (Name × DeclKind)}
    {fns : List (String × Nat × Bool)} (zero : V 0) (hc : Visible V cells) (he : Visible V env) :
    Keeps (W := W) V (initClosures code cells env decls fns part) (initClosures code cells env decls fns part) := by
  induction decls generalizing fns part <;> cases fns <;> unfold initClosures <;> keeps

keeps_rule enterBlock
keeps_rule parameterBindings
keeps_rule strictArgumentsBindings
keeps_rule enterFunction
keeps_rule copyBindings

/-! ## Runtime.ClassOps -/

local macro "region_zero " x:ident : command =>
  `(@[local grind =] private theorem $(Lean.mkIdent (x.getId ++ `region_zero)) : ($x).region = 0 := rfl)

region_zero objectConstructorLink
region_zero domExceptionConstructorLink
region_zero errorConstructorLink
region_zero mapConstructorLink
region_zero setConstructorLink

@[grind ←] private theorem visible_derivedCtorCode {env : Env} {ctor : Option (List Stmt × SuperCall × Func)}
    {fields : List (PropertyKey × Expr)} (h : Visible V env) : Visible V (derivedCtorCode env ctor fields).1 := by
  have := visible_capture (names := derivedCtorFree ctor ++ fields.flatMap (·.2.free)) h
  unfold derivedCtorCode
  grind


keeps_rule isConstructor
keeps_rule finishClassParents
keeps_rule classParentsNonNull
keeps_rule classParents
keeps_rule initCapturedReceiver
keeps_rule Machine.derivedClassStart
keeps_rule constructParent
keeps_rule initDerivedFields
keeps_rule forwardFreshArguments

theorem evalSuperArguments.keeps {evalArgs evalArgs' : List Expr → M W (List Val)} {env : Env} {received : List Val}
    (zero : V 0) (h : ∀ args, Keeps V (evalArgs args) (evalArgs' args)) (he : Visible V env) (hr : Visible V received) :
    ∀ args, Keeps V (evalSuperArguments evalArgs env received args) (evalSuperArguments evalArgs' env received args)
  | .forward => by unfold evalSuperArguments; keeps
  | .explicit _ => by unfold evalSuperArguments; keeps
  | .conditional _ yes no => by
    have yes := evalSuperArguments.keeps zero h he hr yes
    have no := evalSuperArguments.keeps zero h he hr no
    unfold evalSuperArguments
    keeps

keeps_rule getSuperProp
keeps_rule evalStaticInitializers induction rest
keeps_rule constructorProto
keeps_rule constructorReceiver
keeps_rule baseConstructorResult
keeps_rule Machine.baseClassStart
keeps_rule Machine.baseClassFinish
keeps_rule Machine.derivedClassFinish
keeps_rule finishDerivedMembers

/-! ## Machine.AsyncPrefix -/

attribute [local grind =] AsyncPrefix.pendingObject

keeps_rule AsyncPrefix.allocate
keeps_rule AsyncPrefix.settle
keeps_rule AsyncPrefix.resolveObject
keeps_rule AsyncPrefix.complete

/-! ## Runtime.AsyncOps -/

keeps_rule awaitedPromise

/-! ## Machine.CallDispatch -/

@[grind ←] private theorem visible_hostNewTarget {snapshot : Option ErrorRealmSnapshot} {name : HostIdentity} {target : Val}
    (h : Visible V target) : Visible V (hostNewTarget snapshot name target) := by
  unfold hostNewTarget
  split <;> simp [h]

keeps_rule startGenerator
keeps_rule constructDirectObject
keeps_rule hostNew

/-! ## Machine.ConstructDispatch -/

keeps_rule dispatchConstruct

/-! ## Machine.Iterator -/

keeps_rule readNumericArray
keeps_rule getIterator
keeps_rule iteratorStep
keeps_rule nativeIteratorReturn
keeps_rule callIteratorReturn
keeps_rule iteratorClose

/-- Relates the evaluator's calls at two step bounds. -/
abbrev Call.Keeps (V : Nat → Prop) (call call' : Call W) : Prop :=
  ∀ f, Visible V f → ∀ this, Visible V this → ∀ args, Visible V args → CoreJS.Keeps V (call f this args) (call' f this args)

theorem _root_.Option.elim.keeps {α β : Type} [HasVisible α] [HasVisible β] {o : Option α} {m m' : M W β}
    {f f' : α → M W β} (ho : Visible V o) (none : Keeps V m m') (some : ∀ a, Visible V a → Keeps V (f a) (f' a)) :
    Keeps V (o.elim m f) (o.elim m' f') := by
  cases o with
  | none => exact none
  | some a => exact some a (visible_some.1 ho)

theorem collectIterator.keeps {call call' : Call W} {n m : Nat} {cursor : IteratorCursor} (zero : V 0)
    (hc : call.Keeps V call') (le : n ≤ m) (h : Visible V cursor) :
    Keeps V (collectIterator call n cursor) (collectIterator call' m cursor) := by
  induction n generalizing m cursor with
  | zero => exact outOfFuel.keeps
  | succ n ih =>
    obtain ⟨m, rfl⟩ := Nat.exists_eq_add_of_lt le
    have next {cursor} := @ih (n + m) cursor (by omega)
    unfold collectIterator
    keeps

theorem iteratorValues.keeps {call call' : Call W} {n m : Nat} {source : Val} (zero : V 0)
    (hc : call.Keeps V call') (le : n ≤ m) (h : Visible V source) :
    Keeps V (iteratorValues n call source) (iteratorValues m call' source) :=
  (getIterator.keeps zero _ _ hc _ h).bind fun _ seen => collectIterator.keeps zero hc le seen

/-! ## Runtime.HostCall.Conversation -/

keeps_rule perform
keeps_rule toldOf

end CoreJS

end
