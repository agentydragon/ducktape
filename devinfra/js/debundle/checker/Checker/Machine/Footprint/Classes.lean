module

public import Checker.Machine.Footprint.Symbolic
public import EsmSplit.CoreJS.Machine.Machine

public section

/-! Method definitions and class construction, composed from the store
operations. Heritage reads the parent's constructor kind and its own
`prototype` property. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : State World.probe}

/-- Set up an object the current operation allocated. -/
def initialize? (a : Addr) (f : Obj → Obj) : Search (Run s (fun w => (initializeObj a f : M w Unit))) :=
  if here : a.region = s.region then do
    return (← modifyObj? a f).cast fun w t region _ => by simp only [initializeObj, region, here, ↓reduceIte]
  else
    return (Run.ret ()).cast fun w t region _ => by simp only [initializeObj, region, here, ↓reduceIte]; rfl

private def classMethod? (env : Env) (home : Addr) (key : PropertyKey) (affix : String) (f : Func) :
    Search (Run s (fun w => (makeClassMethod env home key affix f : M w Val))) :=
  match key with
  | .str name => makeFunc? { env with home := some home } f (.fixed (affix ++ name))
  | .symbol (.wellKnown sym) => makeFunc? { env with home := some home } f (.fixed (affix ++ s!"[{sym.description}]"))
  | .symbol (.fresh _) | .symbol (.registered _) => failure

private def methodDesc (kind : Machine.MethodKind) (enumerable : Bool) (closure : Val) : Desc :=
  { (match kind with
    | .method => { value := some closure, writable := some true }
    | .getter => { get := some closure }
    | .setter => { set := some closure } : Desc) with
    enumerable := some enumerable, configurable := some true }

/-- MethodDefinitionEvaluation after the key. -/
def defineMethod? (env : Env) (target home : Addr) (key : PropertyKey) (enumerable : Bool)
    (kind : Machine.MethodKind) (f : Func) (own : target.region ≠ 0) :
    Search (Run s (fun w => (Machine.defineMethod env target home key enumerable kind f : M w Unit))) := do
  let closure ← classMethod? (s := s) env home key
    (match kind with | .method => "" | .getter => "get " | .setter => "set ") f
  return (← closure.bind (g := fun w v => (defineOwn target key (methodDesc kind enumerable v) : M w Unit)) fun v =>
    defineOwn? target key (methodDesc kind enumerable v) own).cast fun _ _ _ _ => by cases kind <;> rfl

/-! ## Classes -/

/-- A prototype and a constructor that name each other. -/
private def linked? {α : Type} (proto : Obj) (constructor : Addr → Obj) (result : Addr → Addr → α) :
    Search (Run s (fun w => (do
      let p ← alloc proto
      let c ← alloc (constructor p)
      initializeObj p fun o => { o with props := [("constructor", .data (.obj c) true false true)] }
      pure (result p c) : M w α))) := do
  (← alloc? proto).bind fun p => do
    (← alloc? (constructor p)).bind fun c => do
      (← initialize? p _).then_ (g := fun w _ => (pure (result p c) : M w α)) fun _ _ => blind_pure _

def baseClassStart? (env : Env) (name : DisplayName) (ctor : Func) (members : List ClassMember) :
    Search (Run s (fun w => (Machine.baseClassStart env name ctor members : M w (Addr × Addr × Env)))) := do
  let closed (proto : Addr) := { env with home := some proto }.capture (ctor.free ++ freeMembers members)
  return (← linked? { proto := some objectProto, props := [] }
    (fun proto =>
      { proto := some functionProto, code := some (.closure ctor (closed proto) []),
        props := [("length", .data (.num (Float.ofNat ctor.length)) false false true),
          ("name", name.property), ("prototype", .data (.obj proto) false false false)] })
    fun proto c => (proto, c, closed proto)).cast fun _ _ _ _ => rfl

def derivedClassStart? (env : Env) (name : DisplayName) (parents : Addr × Option Addr)
    (ctor : Option (List Stmt × SuperCall × Func)) :
    Search (Run s (fun w => (Machine.derivedClassStart env name parents ctor : M w (Addr × Addr × Env)))) := do
  let inner (proto : Addr) : Env := { env with home := some proto }
  return (← linked? { proto := parents.2, props := [] }
    (fun proto =>
      { proto := some parents.1, code := some (derivedCtorCode (inner proto) ctor []).1,
        props := [("length", .data (.num (Float.ofNat (derivedCtorCode (inner proto) ctor []).2)) false false true),
          ("name", name.property), ("prototype", .data (.obj proto) false false false)] })
    fun proto c => (proto, c, inner proto)).cast fun _ _ _ _ => rfl

private def isConstructor? (a : Addr) : Search (Run s (fun w => (isConstructor (.obj a) : M w Bool))) := do
  (← object? a).then_ fun _ _ => by
    repeat' first
      | exact blind_pure _
      | exact blind_unknown _
      | split

/-- Heritage. A failed check throws the realm's own TypeError, which differs
between worlds, so only a usable parent has a footprint. -/
def classParents? (n : Nat) (base : Val) :
    Search (Run s (fun w => (classParents (Machine.call n) base : M w (Addr × Option Addr)))) :=
  match base with
  | .null => return (Run.ret (functionProto, none)).cast fun _ _ _ _ => rfl
  | .obj a => do
    let kind ← isConstructor? a
    return (← kind.bind (g := fun w ok => (if !ok then throwErr .type "superclass is not a constructor" else do
        let p ← getProp (Machine.call n) (.obj a) (.str "prototype")
        let pp ← match p with
          | .null => pure none
          | .obj a => pure (some a)
          | .host _ => unknown "host superclass prototype"
          | _ => throwErr .type "superclass prototype is not an object or null"
        finishClassParents (.obj a) pp : M w (Addr × Option Addr))) fun ok =>
      if usable : ok = true then do
        let found ← (← getOwn? n (.obj a) (.str "prototype")).run.bind
          (g := fun w p => (do
            let pp ← match p with
              | .null => pure none
              | .obj a => pure (some a)
              | .host _ => unknown "host superclass prototype"
              | _ => throwErr .type "superclass prototype is not an object or null"
            finishClassParents (.obj a) pp : M w (Addr × Option Addr))) fun
          | .null => Run.ofBlind fun _ => blind_pure (a, none)
          | .obj p => Run.ofBlind fun _ => blind_pure (a, some p)
          | _ => failure
        return found.cast fun _ _ _ _ => by subst usable; rfl
      else failure).cast fun _ _ _ _ => rfl
  | _ => failure

/-- An evaluator for the static initializers. -/
abbrev Evals (n : Nat) := ∀ (s : State World.probe) (env : Env) (e : Expr),
  Search (Run s (fun w => (Machine.hooks w n).expr env e))

private def install? (key : Option PropertyKey) (target : Addr) (value : Val) (own : target.region ≠ 0) :
    Search (Run s (fun w => (match key with
      | some key => createData target key value
      | none => pure () : M w Unit))) :=
  match key with
  | some key => createData? target key value own
  | none => return .ret ()

private def statics? (n : Nat) (eval : Evals n) (env : Env) (target : Addr) (own : target.region ≠ 0) :
    (rows : List (Option PropertyKey × Expr)) → (s : State World.probe) →
    Search (Run s (fun w => (evalStaticInitializers ((Machine.hooks w n).expr env) target rows : M w Unit)))
  | [], _ => return .ret ()
  | (key, init) :: rest, s => do
    (← eval s env init).bind fun value => do
      (← install? key target value own).bind fun _ => statics? n eval env target own rest _

private def initSelf? (env : Env) (self : Bool) (name : Name) (v : Val) :
    Search (Run s (fun w => (initSelf env self name v : M w Unit))) :=
  Run.branch (fun _ => initVar? env name v) (fun _ => return .ret ())

def baseClassFinish? (n : Nat) (eval : Evals n) (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) (c : Addr) (closed : Env) (keys : List (Bool × PropertyKey)) :
    Search (Run s (fun w => (Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor members c closed
      keys : M w Val))) :=
  if own : c.region ≠ 0 then do
    return (← (← modifyObj? c _).bind fun _ => do
      (← initSelf? env self name.spelling (.obj c)).bind fun _ => do
        (← statics? n eval { env with this := .obj c, home := some c } c own (staticInitializers members keys) _).then_
          (g := fun w _ => (pure (.obj c) : M w Val)) fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
  else failure

def derivedClassFinish? (n : Nat) (eval : Evals n) (env : Env) (name : DisplayName) (self : Bool)
    (members : List ClassMember) (ctor : Option (List Stmt × SuperCall × Func)) (c : Addr) (ctorEnv : Env)
    (keys : List (Bool × PropertyKey)) :
    Search (Run s (fun w => (Machine.derivedClassFinish (Machine.hooks w n).expr env name self members ctor c ctorEnv
      keys : M w Val))) :=
  if own : c.region ≠ 0 then do
    let fields := (keys.zip (fieldInits members)).filterMap fun ((static, k), init) =>
      if static then none else some (k, init)
    let code : Run s (fun w => (if fields.isEmpty then pure () else
        modifyObj c fun o => { o with code := some (derivedCtorCode ctorEnv ctor fields).1 } : M w Unit)) ←
      Run.branch (fun _ => return .ret ()) (fun _ => modifyObj? c _)
    return (← code.bind fun _ => do
      (← initSelf? env self name.spelling (.obj c)).bind fun _ => do
        (← statics? n eval { env with this := .obj c, home := some c } c own (staticInitializers members keys) _).then_
          (g := fun w _ => (pure (.obj c) : M w Val)) fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
  else failure

end Debundle.Checker.Footprint
end
