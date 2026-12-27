module

public import Checker.Footprint.Classes
public import Checker.Footprint.Construct
public import Checker.Footprint.HostRead
public import Checker.Footprint.Intrinsic
public import Checker.Footprint.Objects
import Checker.Footprint.Arrays
import CoreJS.Machine.Call

public section

/-! The footprint of a machine run, found by following `Machine.run`.

Each transition is blind to the state, one of the store operations of
`Footprint.Run`, a host read of `Footprint.HostRead` with an answer to assume,
or one of the operations of `Footprint.Symbolic` that pass a symbol on. Any
other transition gives no footprint, so every operation that could consult the
host in another way or inspect a symbol is refused, whatever statement or
function body it appears in. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.Machine HostFree

variable {s : Probe}

/-! ## Transitions that ignore the state -/

/-- Controls that only push work: their step is one fixed configuration. -/
def quietEnter : Control → Bool
  | .expr _ e =>
    match e with
    | .undef | .null | .bool _ | .num _ | .str _ | .host _ | .this | .arr _ | .get .. | .chain .. | .assign ..
    | .hasProp .. | .delete ..
    | .assignArray .. | .assignOp .. | .assignLogical .. | .call .. | .callMethod .. | .new .. | .binary .. | .logical .. | .cond .. | .seq .. | .prim .. | .update .. => true
    | .unary op a => !(op matches .typeof) || !(a matches .var _)
    | _ => false
  | .args .. | .target .. | .props .. | .members .. | .fields .. | .stmts .. => true
  | .bindProps .. | .loop .. => true
  | .bind _ _ (.object _) v => !(v matches .undef | .null)
  | .bind _ _ (.defaultValue ..) _ => true
  | .chain _ (.guard :: _) _ _ false => false
  | .chain .. => true
  | .stmt _ s =>
    match s with
    | .expr _ | .bind .. | .decl .. | .varDecl _ | .funDecl _ | .ret _ | .ite .. | .breakScope _ | .brk | .cont | .breakTo _
    | .continueTo _ | .labelScope .. | .labelContinue .. | .throw _ | .tryCatch .. | .tryFinally .. => true
    | _ => false
  | _ => false

theorem blind_enter {w : World} {c : Control} (ok : quietEnter c = true) (h₀ : Hooks World.probe) (h : Hooks w) :
    Blind (enter h₀ c) (enter h c) := by
  cases c with
  | expr env e =>
    cases e with
    | unary op a => cases op <;> cases a <;> first | (cases ok; done) | exact blind_pure _
    | _ => first | (cases ok; done) | exact blind_pure _
  | bindProps _ _ props _ =>
    cases props with
    | nil => exact blind_pure _
    | cons p _ => cases p; exact blind_pure _
  | bind _ _ pattern v =>
    cases pattern with
    | object | defaultValue => cases v <;> first | (cases ok; done) | exact blind_pure _
    | _ => cases ok
  | loop _ _ _ _ _ post => cases post <;> exact blind_pure _
  | args _ es => cases es <;> exact blind_pure _
  | target _ t => cases t <;> exact blind_pure _
  | props _ _ ps =>
    cases ps with
    | nil => exact blind_pure _
    | cons p ps => cases p <;> exact blind_pure _
  | members _ _ _ ms =>
    cases ms with
    | nil => exact blind_pure _
    | cons m ms => cases m <;> exact blind_pure _
  | fields _ _ fs => cases fs <;> exact blind_pure _
  | stmts _ ss => cases ss <;> exact blind_pure _
  | chain env steps v r short =>
    cases steps with
    | nil => exact blind_pure _
    | cons step tail => cases step <;> cases short <;> first | (cases ok; done) | exact blind_pure _
  | stmt env s => cases s <;> first | (cases ok; done) | exact blind_pure _
  | _ => cases ok

/-- Operands an operator converts without calling code or asking the host. -/
def plainOperands (op : BinOp) (x y : Val) : Bool :=
  !Val.isHost x && !Val.isHost y && !objectAddition op x y

/-- `typeof` looks at the state for an object, and at the world for a host value
whose type the language does not fix. -/
def plainOperand : UnOp → Val → Bool
  | .typeof, .obj _ => false
  | .typeof, .host name => (intrinsicType? name).isSome
  | _, v => !Val.isHost v

/-- Only the Boolean operators can use intrinsic truthiness. Nullish
coalescing has its own host observation. -/
def plainLogical (op : LogOp) : Val → Bool
  | .host name => match op with
    | .and | .or => isIntrinsicFunction name
    | .nullish => false
  | _ => true

private theorem logical_local {op : LogOp} {v : Val} (ok : plainLogical op v = true)
    (f g : String → Option HostObjectIdentity) : shortCircuits op v f = shortCircuits op v g := by
  cases v with
  | host name =>
    cases op with
    | nullish => cases ok
    | _ =>
      have known : isIntrinsicFunction name = true := ok
      simp only [shortCircuits, toBoolean, known, ↓reduceIte]
  | _ => exact shortCircuits_local rfl op f g

def quietResume (r : Ret) : Frame → Bool
  | .hasKey .. | .deleteBase ..
  | .objectDone _ | .getBase .. | .chainBase .. | .assignTarget .. | .callCallee .. | .newCallee .. | .methodBase .. | .binaryLeft ..
  | .seqLeft .. | .argTail _ | .targetBase .. | .targetKey _ | .propsRest .. | .exprStmt | .retStmt | .breakScope
  | .membersCons _ | .labelScope _ | .labelContinue _ | .throwStmt | .catch .. | .finally .. | .afterFinally _ | .stmtsRest .. => true
  | .propKey _ _ (.init ..) => true
  | .bindStmt .. | .unitNormal | .bindDefault .. | .bindPropsRest .. | .loopUpdate .. => true
  | .logicalLeft _ op _ => match r with | .val v => plainLogical op v | _ => false
  | .unaryOperand op => match r with | .val v => plainOperand op v | _ => false
  | .binaryRight op x => match r with | .val y => plainOperands op x y | _ => false
  | .argHead _ spread _ => !spread
  | _ => false

theorem blind_binary {w : World} {op : BinOp} {x y : Val} (ok : plainOperands op x y = true)
    (c₀ : Call World.probe) (c : Call w) : Blind (applyBinary c₀ op x y) (applyBinary c op x y) := by
  simp only [plainOperands, Bool.and_eq_true, Bool.not_eq_true'] at ok
  simp only [applyBinary, ok.2, Bool.false_eq_true, ↓reduceIte,
    binop_local ok.1.1 ok.1.2 op w.hostObject World.probe.hostObject]
  exact blind_lift _

private theorem unop_plain {w : World} {op : UnOp} {v : Val} (ok : plainOperand op v = true)
    (s : State World.probe) (t : State w) : unop t op v = unop s op v := by
  cases op with
  | typeof =>
    cases v with
    | obj => cases ok
    | host name =>
      obtain ⟨tag, known⟩ := Option.isSome_iff_exists.mp (show (intrinsicType? name).isSome = true from ok)
      simp only [unop, typeOf, HostValue.typeof?, known, Option.map_some, Option.orElse_some]
    | _ => rfl
  | not =>
    have plain : Val.isHost v = false := by cases v <;> first | rfl | cases ok
    simp only [unop, toBoolean_local plain w.hostObject World.probe.hostObject]
  | _ => rfl

theorem blind_unary {w : World} {op : UnOp} {v : Val} (ok : plainOperand op v = true) :
    Blind (do lift (unop (← getState) op v) : M World.probe Val) (do lift (unop (← getState) op v) : M w Val) := by
  intro s t
  change lift (unop t op v) t = moved (lift (unop s op v) s) t
  rw [unop_plain ok s t]
  exact blind_lift _ s t

local macro "blind" : tactic => `(tactic|
  repeat' first
    | exact blind_pure _
    | exact blind_throw _
    | exact blind_unknown _
    | exact blind_lift _
    | (refine Blind.bind ?_ (fun _ => ?_))
    | split)

theorem blind_resume {w : World} {r : Ret} {f : Frame} (ok : quietResume r f = true) (h₀ : Hooks World.probe)
    (h : Hooks w) : Blind (resume h₀ r f) (resume h r f) := by
  cases f with
  | logicalLeft env op b =>
    cases r with
    | val v =>
      simp only [resume, Ret.val?, pure_bind,
        logical_local (op := op) (v := v) ok w.hostObject World.probe.hostObject]
      blind
    | _ => cases ok
  | unaryOperand op =>
    cases r with
    | val v =>
      intro s t
      change (lift (unop t op v) >>= fun x => give (.val x)) t =
        moved ((lift (unop s op v) >>= fun x => give (.val x) : M World.probe Next) s) t
      rw [unop_plain ok s t]
      exact ((blind_lift _).bind fun _ => blind_pure _) s t
    | _ => cases ok
  | binaryRight op x =>
    cases r with
    | val y =>
      simp only [resume, Ret.val?, pure_bind]
      exact (blind_binary ok _ _).bind fun _ => blind_pure _
    | _ => cases ok
  | argHead env spread es =>
    cases spread with
    | true => cases ok
    | false => cases r <;> (simp only [resume, Ret.val?, mismatch]; blind)
  | propKey env a p =>
    cases p <;> first
      | (cases ok; done)
      | (cases r <;> (simp only [resume, Ret.val?, mismatch, toKey]; blind))
  | hasKey | deleteBase
  | bindStmt | unitNormal | bindDefault | bindPropsRest
  | loopUpdate | objectDone | getBase | chainBase | assignTarget | callCallee | newCallee | methodBase | binaryLeft | seqLeft | argTail
  | targetBase | targetKey | propsRest | membersCons | exprStmt | retStmt | breakScope | labelScope | labelContinue | throwStmt
  | «catch» | «finally» | afterFinally | stmtsRest =>
    cases r <;> (simp only [resume, Ret.val?, Ret.vals?, Ret.ref?, Ret.unit?, Ret.flow?, Ret.keys?, mismatch, give]; blind)
  | _ => cases ok

/-- Frames that drop a throw, and handlers without a parameter. -/
def quietUnwind : Frame → Bool
  | .assignStep _ _ _ (some _) | .assignRest _ _ _ (some _) => false
  | .catch _ (some _) _ | .bindElemGuard _ _ _ (some _) _ | .forOfTurn .. => false
  | _ => true

theorem blind_unwind {w : World} {f : Frame} (ok : quietUnwind f = true) (v : Val) (h₀ : Hooks World.probe)
    (h : Hooks w) : Blind (unwind h₀ v f) (unwind h v f) := by
  cases f with
  | assignStep _ _ _ cursor | assignRest _ _ _ cursor => cases cursor <;> first | (cases ok; done) | exact blind_pure _
  | bindElemGuard _ _ _ cursor _ => cases cursor <;> first | (cases ok; done) | exact blind_throw _
  | «catch» env param handler => cases param <;> first | (cases ok; done) | exact blind_pure _
  | forOfTurn => cases ok
  | _ => exact blind_pure _

theorem blind_key {w : World} (v : Val) : Blind (w := w) (toKey v) (toKey v) := blind_lift _

theorem blind_val {w : World} (r : Ret) : Blind (w := w) (Ret.val? r) (Ret.val? r) := by
  cases r <;> first | exact blind_pure _ | exact blind_unknown _

theorem blind_flow {w : World} (r : Ret) : Blind (w := w) (Ret.flow? r) (Ret.flow? r) := by
  cases r <;> first | exact blind_pure _ | exact blind_unknown _

theorem blind_result {w : World} (f : Flow) : Blind (w := w) (Flow.functionResult f) (Flow.functionResult f) := by
  cases f <;> exact blind_pure _

/-! ## The interpreter -/

private abbrev Calls (n : Nat) := ∀ (s : Probe) (f this : Val) (args : List Val),
  Search (Symbolic s (fun w _ => (Machine.call n f this args : M w Val)))

private def selfScope? (env : Env) (self : Bool) (name : Name) :
    Search (Run s (fun w => (selfScope env self name : M w Env))) :=
  Run.branch (fun _ => declare? env _) (fun _ => return .ret env)

private def give? {m : ∀ w, M w Val} (a : Run s m) :
    Search (Run s (fun w => m w >>= fun v => (give (.val v) : M w Next))) :=
  a.then_ (g := fun w v => (give (.val v) : M w Next)) fun _ _ => blind_pure _

private def done? (r : Ret) {m : ∀ w, M w Unit} (a : Run s m) :
    Search (Run s (fun w => m w >>= fun _ => (give r : M w Next))) :=
  a.then_ (g := fun w _ => (give r : M w Next)) fun _ _ => blind_pure _

private def giveOpen {m : ∀ w, Valuation → M w Val} (a : Symbolic s m) :
    Symbolic s (fun w σ => m w σ >>= fun v => (give (.val v) : M w Next)) :=
  a.map (fun v => ((.ret (.val v), []) : Next)) (fun _ v => (.ret (.val v), [])) fun _ _ => rfl

private def doneOpen (v : Val) {m : ∀ w, Valuation → M w Unit} (a : Symbolic s m) :
    Symbolic s (fun w σ => m w σ >>= fun _ => (give (.val (fill σ v)) : M w Next)) :=
  a.map (fun _ => ((.ret (.val v), []) : Next)) (fun σ _ => (.ret (.val (fill σ v)), [])) fun _ _ => rfl

private def writeLiteral? (env : Env) (x : Name) (v : Val) : Search (Run s (fun w => (writeVar env x v : M w Unit))) := do
  if plain : closed v = true then
    return ((← writeVar? env x v).cast (m' := fun w _ => (writeVar env x v : M w Unit)) fun _ σ _ _ _ => by
      rw [Fill.fixed plain σ]).run
  else failure

/-- A unary operator on a value. For an object, `typeof` asks whether it is callable. -/
private def unary? (op : UnOp) (v : Val) : Search (Run s (fun w => (do lift (unop (← getState) op v) : M w Val))) :=
  if ok : plainOperand op v then Run.ofBlind fun _ => blind_unary ok
  else
    match op, v with
    | .typeof, .obj a =>
      let callable := (s.objAt a).any fun o => o.proxy.map (·.callable) |>.getD o.code.isSome
      let tag := if callable then TypeofTag.function.text else TypeofTag.object.text
      return ⟨[.object a], [], .ok (.str tag), fun w t _ agree => ⟨trivial, fun _ => by
        have here := agree.object (a := a) (by simp)
        have same : unop t .typeof (.obj a) = .ok (.str tag) := by
          simp only [unop, typeOf, isCallable, here, s.state_objAt]; rfl
        change lift (unop t .typeof (.obj a)) t = _
        rw [same]; rfl⟩⟩
    | _, _ => failure

/-- Expressions other than a variable, and statements. -/
private def enterLiteral? (n : Nat) (call : Calls n) (c : Control) (s : Probe) :
    Search (Run s (fun w => enter (Machine.hooks w n) c)) :=
  if ok : quietEnter c then Run.ofBlind fun w => blind_enter ok _ (Machine.hooks w n)
  else
    match c with
    | .bind env kind (.array elems rest) v => arrayBind? n call env kind elems rest v
    | .assignElems env targets source cursor => assignElems? n call env targets source cursor
    | .bindElems env kind elems cursor rest => bindElems? n call env kind elems cursor rest
    | .bindRest env kind cursor rest => bindRest? n call env kind cursor rest
    | .expr env (.func f) => do return (← give? (← makeFunc? env f)).cast fun _ _ _ _ => rfl
    | .expr env (.obj props) => do
      return (← (← alloc? { proto := some objectProto, props := [] }).then_
        (g := fun w a => (pure (.props env a props, [.objectDone a]) : M w Next)) fun _ _ => blind_pure _).cast
        fun _ _ _ _ => rfl
    | .expr _ (.regexp data) => do
      return (← (← alloc? (regexpObject data)).then_ (g := fun w a => (give (.val (.obj a)) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .expr env (.cls name self ctor members) => do
      return (← (← selfScope? env self name.spelling).bind (g := fun w env => (do
          let (proto, c, closed) ← Machine.baseClassStart env name ctor members
          pure (.members env proto c members, [.baseClassMembers env name self ctor members c closed]) : M w Next))
        fun env => do
          (← baseClassStart? env name ctor members).then_ (g := fun w (proto, c, closed) =>
            (pure (.members env proto c members, [.baseClassMembers env name self ctor members c closed]) : M w Next))
            fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .expr env (.derived name self parent members ctor) => do
      return (← (← selfScope? env self name.spelling).then_
        (g := fun w env => (pure (.expr env parent, [.derivedParent env name self members ctor]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .stmt env (.forOf kind pat source body) => do
      (← enterBlock? env [.bind kind pat .undef]).then_ fun _ _ => blind_pure _
    | .forOfNext env kind pat body cursor => do
      (← iteratorStep? n call cursor true).then_ fun step _ => by
        cases step with
        | none => exact blind_pure _
        | some pair => cases pair; exact blind_pure _
    | .forOfTurn env kind pat body value => do
      (← enterBlock? env [.bind kind pat .undef]).then_ fun _ _ => blind_pure _
    | .stmt env (.loop init test update body post) => do
      return (← (← enterBlock? env init).then_
        (g := fun w env => (pure (.stmts env init, [.loopInit env init test update body post]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .stmt env (.block ss) => do
      return (← (← enterBlock? env ss).then_ (g := fun w env => (pure (.stmts env ss, []) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | _ => failure

/-- [[Get]] on an ordinary property, or on a host object. -/
private def get? (answers : Answers) (n : Nat) (call : Calls n) (base key : Val) :
    Search (Symbolic s (fun w _ => (getProp (Machine.call n) base key : M w Val))) :=
  match base with
  | .host name => do (← getHost? answers n name key).lift?
  | .obj a =>
    getOwn? n (.obj a) key (fun g a => call s (.obj g) (.obj a) []) fun _ => do
      (← readProperty? n call a key).lift?
  | _ => failure

private def storeOpen? (env : Env) (kind : DeclKind) (x : Name) (v : Val) : Search (Symbolic s (fun w σ =>
    (if kind == .var then writeVar env x (fill σ v) else initVar env x (fill σ v) : M w Unit))) :=
  if var : (kind == .var) = true then
    do return (← writeVar? env x v).cast fun _ _ _ _ _ => by rw [ite_eq_left var]
  else do return (← initOpen? env x v).cast fun _ _ _ _ _ => by rw [ite_eq_right var]

private def enter? (n : Nat) (call : Calls n) (c : Control) (s : Probe) :
    Search (Symbolic s (fun w _ => enter (Machine.hooks w n) c)) :=
  match c with
  | .bind env kind (.name x) v =>
    if plain : closed v = true then do
      let store ← storeOpen? env kind x v
      return (store.map (fun _ => (.ret .unit, [])) (fun _ _ => (.ret .unit, []))
        fun _ _ => rfl).cast fun _ σ _ _ _ => by rw [Fill.fixed plain σ]; cases kind <;> rfl
    else failure
  | .expr env (.var x) => do return (giveOpen (← readVar? env x)).cast fun _ _ _ _ _ => rfl
  | .expr env (.unary .typeof (.var x)) =>
    if absent : (env.vars.lookup x).isNone then
      return (Symbolic.ret (.ret (.val (.str "undefined")), [])).cast fun _ _ _ _ _ => by
        simp only [enter, absent, ↓reduceIte]; rfl
    else do
      return (giveOpen (← (← readVar? env x).bind (g := fun w _ v => (do lift (unop (← getState) .typeof v) : M w Val)) fun v => do
        if plain : closed v = true then
          return (← (← unary? .typeof v).lift?).cast fun _ σ _ _ _ => by rw [Fill.fixed plain σ]
        else failure)).cast fun _ _ _ _ _ => by
          simp only [enter, absent, Bool.false_eq_true, ↓reduceIte, bind_assoc]
  | c => do (← enterLiteral? n call c s).lift?

/-- A class method, getter or setter on the prototype or the constructor. -/
private def member? (env : Env) (proto c : Addr) (static : Bool) (k : Val) (kind : Machine.MethodKind) (f : Func)
    (ms : List ClassMember) : Search (Run s (fun w => (do
      let key ← toKey k
      defineMethod env (if static then c else proto) (if static then c else proto) key false kind f
      pure (.members env proto c ms, [.membersCons none]) : M w Next))) :=
  if own : (if static then c else proto).region ≠ 0 then do
    (← Run.ofBlind fun _ => blind_key k).bind fun key => do
      (← defineMethod? env _ _ key false kind f own).then_ fun _ _ => blind_pure _
  else failure

/-- GetValue on a reference to a variable or a property. -/
private def load? (answers : Answers) (n : Nat) (call : Calls n) (env : Env) : (ref : Ref) →
    Search (Run s (fun w => (getRef (Machine.call n) env ref : M w Val)))
  | .name x => do return (← readVar? env x).run.cast fun _ _ _ _ => rfl
  | .prop base key => do return (← get? answers n call base key).run.cast fun _ _ _ _ => rfl
  | _ => failure

/-- PutValue on such a reference. -/
private def store? (n : Nat) (call : Calls n) (env : Env) (v : Val) : (ref : Ref) →
    Search (Run s (fun w => (putRef (Machine.call n) env ref v : M w Unit)))
  | .name x => do return (← writeLiteral? env x v).cast fun _ _ _ _ => rfl
  | .prop base key => do return (← setProperty? n call base key v).cast fun _ _ _ _ => rfl
  | _ => failure

/-- The rest of an update expression, once the old value is read. -/
private def updated {w : World} (call : Call w) (env : Env) (ref : Ref) (inc pre : Bool) (v : Val) : M w Next := do
  match v with
  | .bigint old =>
    let new := if inc then old + 1 else old - 1
    putRef call env ref (.bigint new)
    give (.val (.bigint (if pre then new else old)))
  | v =>
    let old ← lift (toNumber v)
    let new := if inc then old + 1.0 else old - 1.0
    putRef call env ref (.num new)
    give (.val (.num (if pre then new else old)))

/-- [ToNumeric](https://tc39.es/ecma262/#sec-tonumeric) of an object can run code, so it has no footprint here. -/
private def updated? (n : Nat) (call : Calls n) (env : Env) (ref : Ref) (inc pre : Bool) (v : Val) :
    Search (Run s (fun _ => updated (Machine.call n) env ref inc pre v)) :=
  match v with
  | .bigint old => do
    return (← done? _ (← store? n call env (.bigint (if inc then old + 1 else old - 1)) ref)).cast fun _ _ _ _ => rfl
  | .undef | .null | .bool _ | .num _ | .str _ => do
    return (← (← Run.ofBlind fun _ => blind_lift (toNumber _)).bind
      (g := fun w old => (do
        putRef (Machine.call n) env ref (.num (if inc then old + 1.0 else old - 1.0))
        give (.val (.num (if pre then (if inc then old + 1.0 else old - 1.0) else old))) : M w Next)) fun old => do
        done? _ (← store? n call env (.num (if inc then old + 1.0 else old - 1.0)) ref)).cast fun _ _ _ _ => rfl
  | _ => failure

private def advance? (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (post : Bool) :
    Search (Run s (fun w => (loopAdvance env fresh test update body post : M w Next))) := do
  (← copyBindings? env fresh).then_ fun _ _ => blind_pure _

private def afterBody? (n : Nat) (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (post : Bool) :
    (flow : Flow) → Search (Run s (fun w => resume (Machine.hooks w n) (.flow flow)
      (.loopBody env fresh test update body post)))
  | .brk | .ret _ | .breakTo _ | .continueTo _ => Run.ofBlind fun _ => blind_pure _
  | .normal | .cont => do
    return (← Run.branch (c := post = true)
      (m := fun w => (pure (.expr env test, [.loopPostTest env fresh test update body post]) : M w Next))
      (fun _ => Run.ofBlind fun _ => blind_pure _) (fun _ => advance? env fresh test update body post)).cast fun _ _ _ _ => rfl

private def truth? (v : Val) : Search (Run s (fun w => (lift (toBoolean v w.hostObject) : M w Bool))) :=
  if plain : Val.isHost v = false then
    Run.ofBlind fun w => by rw [toBoolean_local plain w.hostObject World.probe.hostObject]; exact blind_lift _
  else failure

/-- A saved method reaches the same primitive as a primitive frame.
Keep the operation rules here; callers only adapt the result to the frame. -/
private def primitive? (answers : Answers) (n : Nat) (call : Invoke n) (p : Prim) (args : List Val) :
    Search (Run s (fun w => (prim (Machine.call n) p args : M w Val))) :=
  match p with
  | .defineProperty => defineProperty? n call args
  | .defineProperties => defineProperties? n call args
  | other => hostPrim? answers (fun _ => Machine.call n) other args

private def operand? (r : Ret) : Search (Run s (fun w => (r.val? : M w Val))) :=
  Run.ofBlind fun _ => blind_val r

private def resumeLiteral? (answers : Answers) (n : Nat) (call : Calls n) (eval : Evals n) (r : Ret) (f : Frame) (s : Probe) :
    Search (Run s (fun w => resume (Machine.hooks w n) r f)) :=
  if ok : quietResume r f then Run.ofBlind fun w => blind_resume ok _ (Machine.hooks w n)
  else
    match f, r with
    | .forOfSource env kind pat body, .val v => do
      return (← (← acquire? n call v).then_
        (g := fun w cursor => (pure (.forOfNext env kind pat body cursor, []) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .forOfBound env body, .unit => return .ret _
    | .forOfTurn env kind pat body next, .flow flow => by
      simp only [resume, Ret.flow?, pure_bind]
      cases flow <;> first
        | exact pure (.ret _)
        | exact do (← close? n call next _).then_ fun _ _ => blind_pure _
    | .loopInit env init test update body post, .flow _ => do
      let fresh := perIterationBindings init
      return (← (← copyBindings? env fresh).then_
        (g := fun w env => (pure (.loop env fresh test update body post, []) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .loopBody env fresh test update body post, .flow flow => afterBody? n env fresh test update body post flow
    | .fieldValue env a key init rest, .val v =>
      if own : a.region ≠ 0 then do
        let install : Run s (fun w => (if !init.installsPrivate then createData a key v else pure () : M w Unit)) ←
          Run.branch (fun _ => createData? a key v own) (fun _ => return .ret ())
        return (← install.then_ (g := fun w _ => (pure (.fields env a rest, []) : M w Next))
          fun _ _ => blind_pure _).cast fun _ _ _ _ => by
            simp only [resume, Ret.val?, pure_bind]
            cases init.installsPrivate <;> rfl
      else failure
    | .baseClassMembers env name self ctor members c closed, .keys keys => do
      return (← give? (← baseClassFinish? n eval env name self ctor members c closed keys)).cast fun _ _ _ _ => rfl
    | .derivedParent env name self members ctor, .val base => do
      return (← (← classParents? n base).bind (g := fun w parents => (do
          let (proto, c, ctorEnv) ← Machine.derivedClassStart env name parents ctor
          pure (.members env proto c members, [.derivedMembers env name self members ctor c ctorEnv]) : M w Next))
        fun parents => do
          (← derivedClassStart? env name parents ctor).then_ (g := fun w (proto, c, ctorEnv) =>
            (pure (.members env proto c members, [.derivedMembers env name self members ctor c ctorEnv]) : M w Next))
            fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .derivedMembers env name self members ctor c ctorEnv, .keys keys => do
      return (← give? (← derivedClassFinish? n eval env name self members ctor c ctorEnv keys)).cast fun _ _ _ _ => rfl
    | .argHead env true es, .val v => spread? n call env es v
    | .assignSource env targets, .val v => assignSource? n call env targets v
    | .assignStep env rest source cursor, .ref ref => assignStep? n call env rest source cursor ref
    | .assignRest env rest source cursor, .val _ => return .ret ((.assignElems env rest source cursor, []) : Next)
    | .bindElemGuard env kind elems cursor rest, .unit => return .ret ((.bindElems env kind elems cursor rest, []) : Next)
    | .memberKey env proto c (.method static _ f) ms, .val k => do
      return (← member? env proto c static k .method f ms).cast fun _ _ _ _ => rfl
    | .memberKey env proto c (.getter static _ f) ms, .val k => do
      return (← member? env proto c static k .getter f ms).cast fun _ _ _ _ => rfl
    | .memberKey env proto c (.setter static _ f) ms, .val k => do
      return (← member? env proto c static k .setter f ms).cast fun _ _ _ _ => rfl
    | .memberKey env proto c (.field static _ _) ms, .val k => do
      return (← (← Run.ofBlind fun _ => blind_key k).then_
        (g := fun w key => (pure (.members env proto c ms, [.membersCons (some (static, key))]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .propKey env a (.method _ f), .val k =>
      if own : a.region ≠ 0 then do
        return (← (← Run.ofBlind fun _ => blind_key k).bind
          (g := fun w key => (do defineMethod env a a key true .method f; give .unit : M w Next)) fun key => do
          done? .unit (← defineMethod? env a a key true .method f own)).cast fun _ _ _ _ => rfl
      else failure
    | .propKey env a (.getter _ f), .val k =>
      if own : a.region ≠ 0 then do
        return (← (← Run.ofBlind fun _ => blind_key k).bind
          (g := fun w key => (do defineMethod env a a key true .getter f; give .unit : M w Next)) fun key => do
          done? .unit (← defineMethod? env a a key true .getter f own)).cast fun _ _ _ _ => rfl
      else failure
    | .propKey env a (.setter _ f), .val k =>
      if own : a.region ≠ 0 then do
        return (← (← Run.ofBlind fun _ => blind_key k).bind
          (g := fun w key => (do defineMethod env a a key true .setter f; give .unit : M w Next)) fun key => do
          done? .unit (← defineMethod? env a a key true .setter f own)).cast fun _ _ _ _ => rfl
      else failure
    | .propProto a, .val (.obj parent) => do
      return (← done? .unit (← initialize? a fun o => { o with proto := some parent })).cast fun _ _ _ _ => rfl
    | .propProto a, .val .null => do
      return (← done? .unit (← initialize? a fun o => { o with proto := none })).cast fun _ _ _ _ => rfl
    | .assignPut _ (.prop base key), .val v => do
      return (← done? (.val v) (← setProperty? n call base key v)).cast fun _ _ _ _ => rfl
    | .bindPropKey env kind field rest value, .val key => do
      return (← (← get? answers n call value key).run.then_
        (g := fun w v => (pure (.bind env kind field v, [.bindPropsRest env kind rest value]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .assignLogicalTarget env op rhs, .ref ref => do
      return (← (← load? answers n call env ref).bind (g := fun w old => (do
          if ← lift (shortCircuits op old w.hostObject) then give (.val old)
          else pure (.expr env rhs, [.assignPut env ref]) : M w Next)) fun old =>
        if plain : Val.isHost old = false then Run.ofBlind fun w => by
          rw [shortCircuits_local plain op w.hostObject World.probe.hostObject]
          blind
        else failure).cast fun _ _ _ _ => rfl
    | .assignOpTarget env op rhs, .ref (.prop base key) => do
      return (← (← get? answers n call base key).run.then_
        (g := fun w old => (pure (.expr env rhs, [.assignOpRhs env (.prop base key) op old]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .assignOpRhs _ (.prop base key) op old, .val y =>
      if ok : plainOperands op old y then do
        let value : Run s (fun w => (applyBinary (Machine.call n) op old y : M w Val)) ←
          Run.ofBlind fun _ => blind_binary ok _ _
        return (← value.bind (g := fun w v => (do setProp (Machine.call n) base key v; give (.val v) : M w Next)) fun v => do
          done? (.val v) (← setProperty? n call base key v)).cast fun _ _ _ _ => rfl
      else failure
    | .assignOpTarget env op rhs, .ref (.name x) => do
      return (← (← readVar? env x).run.then_
        (g := fun w old => (pure (.expr env rhs, [.assignOpRhs env (.name x) op old]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .assignOpRhs env (.name x) op old, .val y =>
      if ok : plainOperands op old y then do
        let value : Run s (fun w => (applyBinary (Machine.call n) op old y : M w Val)) ←
          Run.ofBlind fun _ => blind_binary ok _ _
        return (← value.bind (g := fun w v => (do writeVar env x v; give (.val v) : M w Next)) fun v => do
          done? (.val v) (← writeLiteral? env x v)).cast fun _ _ _ _ => rfl
      else failure
    | .methodKey env base args, .val key => do
      return (← (← get? answers n call base key).run.then_
        (g := fun w callee => (pure (.args env args, [.callArgs callee base]) : M w Next)) fun _ _ => blind_pure _).cast
        fun _ _ _ _ => rfl
    | .chainGet env tail value, .val key => do
      return (← (← get? answers n call value key).run.then_
        (g := fun w v => (pure (.chain env tail v value false, []) : M w Next)) fun _ _ => blind_pure _).cast
        fun _ _ _ _ => rfl
    | .unaryOperand op, .val v => do
      return (← give? (← unary? op v)).cast fun _ _ _ _ => rfl
    | .updateTarget env inc pre, .ref ref => do
      return (← (← load? answers n call env ref).bind (g := fun _ v => updated (Machine.call n) env ref inc pre v)
        (updated? n call env ref inc pre)).cast fun _ _ _ _ => rfl
    -- Reached through ordinary descriptor lookup and the getter's closure.
    -- Only the receiver slot remains to be read; use the runtime's result,
    -- including the prototype special case and incompatible receiver throw.
    | .primArgs (.regExpGet .source), .vals [.obj a] => do
      let value ← (← object? a).then_ (g := fun w o => (regexpSlot a o.regexp none : M w Val)) fun o _ => by
        cases o.regexp <;> simp only [regexpSlot]
        · split <;> first | exact blind_pure _ | exact blind_throw _
        · exact blind_pure _
      return (← give? value).cast fun _ _ _ _ => rfl
    | .primArgs .forInKeys, .vals [.obj a] => do
      return (← give? (← forInKeys? a)).cast fun _ _ _ _ => rfl
    | .primArgs .checkForInKeys, .vals [.obj a, .obj table] => do
      return (← give? (← checkForInKeys? a table)).cast fun _ _ _ _ => rfl
    | .primArgs p, .vals vs => do
      return (← give? (← primitive? answers n call p vs)).cast fun _ _ _ _ => rfl
    | _, _ => failure

private def literal? {m : ∀ w, M w Next} (action : Search (Run s m)) :
    Search (Symbolic s (fun w _ => m w)) := do
  (← action).lift?

/-- A frame receives a closed operand, but its result can contain a symbol. -/
private def withOperand? {g : ∀ w, Val → M w Next} (r : Ret)
    (next : ∀ v, Search (Symbolic s (fun w _ => g w v))) :
    Search (Symbolic s (fun w _ => r.val? >>= g w)) :=
  match r with
  | .val v => next v
  | _ => failure

private def giveResult? {m : ∀ w, M w Val} (action : Search (Symbolic s (fun w _ => m w))) :
    Search (Symbolic s (fun w _ => m w >>= fun v => give (.val v))) := do
  return giveOpen (← action)

/-- Follow the evaluator equation itself. Compile a composition only if the whole
equation is covered. An unsupported operation in a selected composition fails
closed; it never retries a failed getter. Other frames use the literal rules. -/
private def deriveResume? (answers : Answers) (n : Nat) (call : Calls n) (eval : Evals n)
    (r : Ret) (f : Frame) (s : Probe) :
    Search (Symbolic s (fun w _ => resume (Machine.hooks w n) r f)) := by
  cases f <;> first
    | (dsimp only [resume]
       with_reducible
         refine withOperand? _ (fun _ => ?_)
         refine giveResult? ?_
       exact get? answers n call _ _)
    | (dsimp only [resume]
       with_reducible
         refine literal? ?_
         refine compose (operand? _) (fun _ {_} => ?_)
         refine compose (truth? _) (fun _ {_} => ?_)
         refine Run.branch (fun _ => ?_) (fun _ => ?_)
       all_goals first | exact advance? _ _ _ _ _ _ | exact Run.ofBlind fun _ => blind_pure _)
    | exact literal? (resumeLiteral? answers n call eval r _ s)

/-- Resume with literal data. Bindings, fields and the results of calls may
still be symbols. -/
private def resumeClosed? (answers : Answers) (n : Nat) (call : Calls n) (construct : Constructs n)
    (eval : Evals n) (r : Ret) (f : Frame) (s : Probe) :
    Search (Symbolic s (fun w _ => resume (Machine.hooks w n) r f)) :=
  match f, r with
  | .callArgs callee this, .vals vs => do
    return (giveOpen (← call s callee this vs)).cast fun _ _ _ _ _ => rfl
  | .chainCall env tail value receiver, .vals vs => do
    return (← (← call s value receiver vs).then_
      (g := fun w v => (pure (.chain env tail v .undef false, []) : M w Next)) fun _ _ => blind_pure _).cast
      fun _ _ _ _ _ => rfl
  | .hasBase key, .val base => do
    return (← (← give? (← hasProp? key base)).lift?).cast fun _ _ _ _ _ => rfl
  | .deleteKey base, .val key => do
    return (← (← give? (← deleteProp? base key)).lift?).cast fun _ _ _ _ _ => rfl
  | .propSpread a excluded, .val source => do
    return (← (← done? .unit (← copySpread? n call a excluded source)).lift?).cast fun _ _ _ _ _ => rfl
  | .primArgs .instanceOf, .vals [v, ctor] => do
    return (← (← give? (← instanceOf? n call v ctor)).lift?).cast fun _ _ _ _ _ => rfl
  | .newArgs callee, .vals vs => do
    return (giveOpen (← (← construct s callee callee vs).lift?)).cast fun _ _ _ _ _ => rfl
  | f, r => deriveResume? answers n call eval r f s

/-- The resumptions that pass a symbol on. Every other one takes literal data. -/
private def resume? (answers : Answers) (n : Nat) (call : Calls n) (construct : Constructs n)
    (eval : Evals n) (r : Ret) (f : Frame) (s : Probe) :
    Search (Symbolic s (fun w σ => resume (Machine.hooks w n) (fill σ r) (fill σ f))) :=
  match f, r with
  | .exprStmt, .val _ => return (Symbolic.ret (.ret (.flow .normal), [])).cast fun _ _ _ _ _ => rfl
  | .argHead env false es, .val v =>
    return (Symbolic.ret (.args env es, [.argTail [v]])).cast fun _ _ _ _ _ => rfl
  | .argTail vs, .vals us =>
    return (Symbolic.ret (.ret (.vals (vs ++ us)), [])).cast fun _ σ _ _ _ => by
      simp only [fill, List.map_append]; rfl
  | .arrayDone, .vals vs => do
    return ((← allocOpen? (arrayObject vs)).map (fun a => (.ret (.val (.obj a)), []))
      (fun _ a => (.ret (.val (.obj a)), [])) fun _ _ => rfl).cast fun _ σ _ _ _ => by
        rw [← arrayObject_fill]; rfl
  | .primArgs (.sparseArray holes), .vals vs => do
    return ((← allocOpen? (sparseArrayObject holes vs)).map (fun a => (.ret (.val (.obj a)), []))
      (fun _ a => (.ret (.val (.obj a)), [])) fun _ _ => rfl).cast fun _ σ _ _ _ => by
        rw [← sparseArrayObject_fill]
        change (resume _ (.vals (fill σ vs)) (.primArgs (.sparseArray holes)) : M _ Next) _ = _
        simp only [resume, Ret.vals?, prim, map_eq_pure_bind, bind_assoc, pure_bind]
        rfl
  | .declStmt env kind x, .val v => do
    let store ← storeOpen? env kind x v
    return (store.map (fun _ => (.ret (.flow .normal), [])) (fun _ _ => (.ret (.flow .normal), []))
      fun _ _ => rfl).cast fun _ _ _ _ _ => by cases kind <;> rfl
  | .assignPut env (.name x), .val v => do
    return (doneOpen v (← writeVar? env x v)).cast fun _ _ _ _ _ => rfl
  | .propValue a key, .val v =>
    if own : a.region ≠ 0 then do
      return ((← createField? a key v own).map (fun _ => (.ret .unit, [])) (fun _ _ => (.ret .unit, []))
        fun _ _ => rfl).cast fun _ _ _ _ _ => rfl
    else failure
  | f, r =>
    if plain : closed f = true ∧ closed r = true then do
      let ran ← resumeClosed? answers n call construct eval r f s
      return ran.cast fun _ σ _ _ _ => by rw [Fill.fixed plain.1 σ, Fill.fixed plain.2 σ]
    else failure

private def unwind? (n : Nat) (call : Calls n) (v : Val) (f : Frame) (s : Probe) :
    Search (Run s (fun w => unwind (Machine.hooks w n) v f)) :=
  if ok : quietUnwind f then Run.ofBlind fun w => blind_unwind ok v _ (Machine.hooks w n)
  else
    match f with
    | .assignStep _ _ _ (some cursor) | .assignRest _ _ _ (some cursor) => close? n call cursor (.error v)
    | .forOfTurn _ _ _ _ next => do
      (← close? (α := Flow) n call next (.error v)).then_ fun _ _ => blind_pure _
    | .bindElemGuard env kind elems (some cursor) rest => unwindElem? n call env kind elems cursor rest v
    | .catch env (some x) handler => do
      return (← (← declare? env [(x, { value := some v, mutable := true })]).then_
        (g := fun w env => (pure (.stmt env handler, []) : M w Next)) fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | _ => failure

/-- Put a transition's result, or the throw it ends with, back over the frames. -/
private def finish {m : ∀ w, Valuation → M w Next} (k : List Frame) (a : Symbolic s m) :
    Symbolic s (fun w σ => Next.over (fill σ k) <$> guarded (m w σ)) :=
  ⟨a.reads, a.edits, (match a.outcome with
    | .ok next => .ok (Next.over k next)
    | .throw v => .ok (.raise v, k)
    | .fuel => .fuel), fun w σ t region agree => ⟨(a.runs w σ t region agree).1, fun host => by
      rw [map_eq_pure_bind, M.bind_apply, guarded, M.bind_apply, CoreJS.attempt, (a.runs w σ t region agree).2 host]
      cases a.outcome with
      | ok next => exact congrArg (fun k => Res.ok (_, k) _) List.map_append.symm
      | _ => rfl⟩⟩

private theorem fill_evaluates {c : Control} (h : evaluates c = true) (σ : Valuation) : fill σ c = c := by
  cases c <;> first | rfl | cases h

private def step? (answers : Answers) (n : Nat) (call : Calls n) (construct : Constructs n)
    (eval : Evals n) (s : Probe) :
    (c : Config) → Search (Symbolic s (fun w σ => Machine.step (Machine.hooks w n) (fill σ c)))
  | (.ret r, f :: k) => do return (finish k (← resume? answers n call construct eval r f s)).cast fun _ _ _ _ _ => rfl
  | (.raise v, f :: k) =>
    if plain : closed f = true then do
      return (finish k (← (← unwind? n call v f s).lift?)).cast fun _ σ _ _ _ => by
        change Machine.step _ (.raise v, fill σ f :: fill σ k) _ = _
        rw [Fill.fixed plain σ]; rfl
    else failure
  | (c, k) =>
    if ok : evaluates c then do
      return (finish k (← enter? n call c s)).cast fun w σ _ _ _ => by
        change Machine.step _ (fill σ c, fill σ k) _ = _
        rw [fill_evaluates ok, step_enter _ ok]
    else failure

/-- Symbols do not decide whether the machine stops. -/
private theorem stop_fill {c : Config} (h : (c.stop? (W := World.probe)).isNone) (σ : Valuation) :
    ((fill σ c : Config).stop? (W := World.probe)).isNone := by
  obtain ⟨c, k⟩ := c
  cases c with
  | ret r =>
    cases k with
    | nil => cases h
    | cons f k =>
      cases r with
      | vals vs =>
        match vs with
        | [] | _ :: _ :: _ => rfl
        | [v] =>
          cases f with
          | primArgs p => cases p <;> first | rfl | cases h
          | _ => rfl
      | _ => rfl
  | raise v => cases k <;> first | rfl | cases h
  | stmt env st =>
    change ((Config.stop? (W := World.probe) (.stmt env st, fill σ k)).isNone) = true
    simp only [Config.stop?, Config.finished?, Config.pause?] at h ⊢
    split
    · rename_i found; split at found <;> simp_all
    · rfl
  | _ => rfl

mutual

private def call? (answers : Answers) : (n : Nat) → Calls n
  | 0, _, _, _, _ => return ⟨[], [], .fuel, fun _ _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩
  | n+1, s, .obj a, this, args => do
    tick
    match found : s.objAt a with
    | none => failure
    | some o =>
      match plain : o.proxy, code : o.code with
      | none, some (.closure f closed _) =>
        if ok : ordinary f then
          let body ← (← (← enterFunction? (s := s) f closed this args).lift?).bind (g := fun w _ env =>
              ((Machine.run n (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult : M w Val)) fun env => do
            let ran ← run? answers n (.stmts env f.body, []) _
            (← ran.then_ fun r _ => blind_flow r).then_ fun r _ => blind_result r
          return ⟨merge body.reads [.object a], body.edits, body.outcome, fun w σ t region agree => by
            have here := agree.object (a := a) (mem_merge.mpr (.inr (by simp)))
            rw [s.state_objAt, found] at here
            obtain ⟨fits, same⟩ := body.runs w σ t region (agree.mono fun p mem => mem_merge.mpr (.inl mem))
            refine ⟨fits, fun host => .trans ?_ (same (host.mono fun p mem => mem_merge.mpr (.inl mem)))⟩
            simp only [ordinary, Bool.and_eq_true, Bool.not_eq_true', Option.isNone_iff_eq_none] at ok
            rw [Machine.call_local (o := fill σ o) here plain code ok.1.1 ok.2 n this args]
            simp only [suspendingLocalCall, ok.1.2, Bool.false_eq_true, ↓reduceIte, ordinaryCallBody]⟩
        else failure
      | _, _ => failure
  | n+1, _, .host Object.definePropertyHandle, _, args => do
    tick
    return (← (← primitive? answers n (call? answers n) .defineProperty args).lift?).cast fun _ _ _ _ _ => by
      rw [Machine.call]
  | n+1, _, .host Object.definePropertiesHandle, _, args => do
    tick
    return (← (← primitive? answers n (call? answers n) .defineProperties args).lift?).cast fun _ _ _ _ _ => by
      rw [Machine.call]
  | n+1, _, .host name, this, args => do
    tick
    (← callIntrinsic? n name this args).lift?
  | _+1, _, _, _, _ => failure

private def construct? (answers : Answers) : (n : Nat) → Constructs n
  | 0, _, _, _, _ => return ⟨[], [], .fuel, fun _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩
  | n+1, _, target, .host name, args =>
    if direct : target = .host name then do
      return (← constructIntrinsic? n name args).cast fun _ _ _ _ => by rw [direct]
    else failure
  | n+1, _, target, .obj a, args => do
    tick
    constructLocal? n (construct? answers n) (fun s c ok => do
      return ((← run? answers n (c, []) s).cast (m' := fun w _ => Machine.run n (c, [])) fun _ σ _ _ _ => by
        change Machine.run _ (c, []) _ = Machine.run _ (fill σ c, []) _
        rw [fill_evaluates ok σ]).run) target a args
  | _+1, _, _, _, _ => failure

private def run? (answers : Answers) : (n : Nat) → (c : Config) → (s : Probe) →
    Search (Symbolic s (fun w σ => (Machine.run n (fill σ c) : M w Ret)))
  | 0, _, _ => return ⟨[], [], .fuel, fun _ _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩
  | _+1, (.ret r, []), _ => return ⟨[], [], .ok r, fun _ _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩
  | _+1, (.raise v, []), _ => return ⟨[], [], .throw v, fun _ _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩
  | n+1, c, s => do
    tick
    if go : (c.stop? (W := World.probe)).isNone then
      let next ← (← step? answers n (call? answers n) (construct? answers n) (fun s env e => do
        return (← (← run? answers n (.expr env e, []) s).then_ fun r _ => blind_val r).run) s c).bind
          (g := fun w _ c => (Machine.run n c : M w Ret)) fun c => run? answers n c _
      return next.cast fun w σ _ _ _ => by rw [run_step (finished_none (stop_fill go σ))]
    else failure

end

/-- The footprint of one statement at one fuel bound. -/
def statement? (answers : Answers) (fuel : Nat) (env : Env) (stmt : Stmt) (s : Probe) :
    Search (Symbolic s (fun w _ => (Machine.execStmt fuel env stmt : M w Flow))) := do
  (← run? answers fuel (.stmt env stmt, []) s).then_ fun r _ => blind_flow r

end Debundle.Checker.Footprint
end
