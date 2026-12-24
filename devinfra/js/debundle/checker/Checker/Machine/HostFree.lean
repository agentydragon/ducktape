module

public import Checker.Machine.ClassWorld
public import Checker.Machine.Declaration
import EsmSplit.CoreJS.Machine.MachineCall
import EsmSplit.CoreJS.OwnDataRead
import EsmSplit.CoreJS.SuspendingFuel

public section

/-! Execute a statement once from the linked probe state and transfer the
result to every world and display.

The interpreter below follows `Machine.run`. It stops with no answer as soon
as an operation could consult the host, so the probe world's own replies are
never used as evidence. Which statements qualify depends on the operations
evaluation reaches, not on the shape of a function body. -/

namespace Debundle.Checker.HostFree

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {α β : Type} {s : State World.probe}

/-- The computed result of `m` from `s`, valid in every world. -/
structure Run (s : State World.probe) (m : ∀ w, M w α) where
  result : Res World.probe α
  transfers : ∀ w d, m w (linkState w d s) = transportResult w d result

/-- Nested activations each receive the remaining fuel, so fuel alone does not
bound the work. The counter does; running out only means there is no answer. -/
abbrev Search := StateT Nat Option

def tick : Search Unit := do
  match ← get with
  | 0 => failure
  | n+1 => set n

namespace Run

def ofIndependent {m : ∀ w, M w α} (h : ∀ w d, WorldIndependent w d (m World.probe) (m w)) : Run s m :=
  ⟨m World.probe s, fun w d => h w d s⟩

def cast {m m' : ∀ w, M w α} (a : Run s m)
    (same : ∀ w d, m' w (linkState w d s) = m w (linkState w d s)) : Run s m' :=
  ⟨a.result, fun w d => (same w d).trans (a.transfers w d)⟩

def bind {m : ∀ w, M w α} {g : ∀ w, α → M w β} (a : Run s m)
    (next : ∀ v t, Search (Run t (fun w => g w v))) : Search (Run s (fun w => m w >>= g w)) :=
  match h : a.result with
  | .ok v t => do
    let b ← next v t
    return ⟨b.result, by intro w d; rw [M.bind_apply, a.transfers, h]; exact b.transfers w d⟩
  | .throw v t => return ⟨.throw v t, by intro w d; rw [M.bind_apply, a.transfers, h]; rfl⟩
  | .unknown why t => return ⟨.unknown why t, by intro w d; rw [M.bind_apply, a.transfers, h]; rfl⟩
  | .fuel => return ⟨.fuel, by intro w d; rw [M.bind_apply, a.transfers, h]; rfl⟩
  | .violated p => return ⟨.violated p, by intro w d; rw [M.bind_apply, a.transfers, h]; rfl⟩

def then_ {m : ∀ w, M w α} {g : ∀ w, α → M w β} (a : Run s m)
    (h : ∀ v w d, WorldIndependent w d (g World.probe v) (g w v)) : Run s (fun w => m w >>= g w) :=
  ⟨(match a.result with
    | .ok v t => g World.probe v t
    | .throw v t => .throw v t
    | .unknown why t => .unknown why t
    | .fuel => .fuel
    | .violated p => .violated p), by
    intro w d
    rw [M.bind_apply, a.transfers]
    cases a.result with
    | ok v t => exact h v w d t
    | _ => rfl⟩

def attempt {m : ∀ w, M w α} (a : Run s m) : Run s (fun w => CoreJS.attempt (m w)) :=
  ⟨(match a.result with
    | .ok v t => .ok (.ok v) t
    | .throw v t => .ok (.error v) t
    | .unknown why t => .unknown why t
    | .fuel => .fuel
    | .violated p => .violated p), by
    intro w d
    rw [CoreJS.attempt, a.transfers]
    cases a.result <;> rfl⟩

end Run

/-! ## Operations that never consult the host -/

@[expose] def Val.isHost : Val → Bool
  | .host _ => true
  | _ => false

def Ret.isHost : Ret → Bool
  | .val v => Val.isHost v
  | _ => false

section Independent

variable {w : World} {d : Display}

theorem toBoolean_local {v : Val} (h : Val.isHost v = false) (f g : String → Option HostObjectIdentity) :
    toBoolean v f = toBoolean v g := by
  cases v <;> first | rfl | (cases h; done)

theorem shortCircuits_local {v : Val} (h : Val.isHost v = false) (op : LogOp)
    (f g : String → Option HostObjectIdentity) : shortCircuits op v f = shortCircuits op v g := by
  cases op <;> cases v <;> first | rfl | (cases h; done)

theorem unop_local {v : Val} (h : Val.isHost v = false) (op : UnOp) (t : State World.probe) :
    unop (linkState w d t) op v = unop t op v := by
  cases op <;> cases v <;> first | rfl | (cases h; done)

theorem strictEq_local {a b : Val} (ha : Val.isHost a = false) (hb : Val.isHost b = false)
    (f g : String → Option HostObjectIdentity) : strictEq a b f = strictEq a b g := by
  cases a <;> cases b <;> first | rfl | (cases ha; done) | (cases hb; done)

theorem looseEq_local {a b : Val} (ha : Val.isHost a = false) (hb : Val.isHost b = false)
    (f g : String → Option HostObjectIdentity) : looseEq a b f = looseEq a b g := by
  cases a <;> cases b <;> first | rfl | (cases ha; done) | (cases hb; done)

theorem binop_local {a b : Val} (ha : Val.isHost a = false) (hb : Val.isHost b = false) (op : BinOp)
    (f g : String → Option HostObjectIdentity) : binop op a b f = binop op a b g := by
  have same : binopNumeric op a b f = binopNumeric op a b g := by
    cases op <;> simp only [binopNumeric, strictEq_local ha hb f g, looseEq_local ha hb f g]
  unfold binop
  split <;> simp only [same]

theorem wi_enterBlock (env : Env) (ss : List Stmt) :
    WorldIndependent w d (enterBlock env ss) (enterBlock env ss) :=
  (wi_declare w env _).bind fun inner => (wi_functions w inner _).bind fun _ => wi_pure w inner

theorem wi_copyBindings (env : Env) (names : List Name) :
    WorldIndependent w d (copyBindings env names) (copyBindings env names) :=
  fun t => wi_declare w env (boundCells t env names) t

theorem wi_enterFunction (f : Func) (closed : Env) (this : Val) (args : List Val) :
    WorldIndependent w d (enterFunction f closed this args) (enterFunction f closed this args) := by
  unfold enterFunction
  apply WorldIndependent.bind
  · unfold strictArgumentsBindings
    split
    · exact (wi_alloc w _).bind fun _ => wi_pure w _
    · exact wi_pure w _
  intro supplied
  apply WorldIndependent.bind
  · unfold parameterBindings
    split
    · exact (wi_alloc w _).bind fun _ => wi_pure w _
    · exact wi_pure w _
  intro params
  exact (wi_declare w _ _).bind fun env => wi_enterBlock env f.body

theorem wi_val (r : Ret) : WorldIndependent w d (Ret.val? r) (Ret.val? r) := by
  cases r <;> exact fun _ => rfl

theorem wi_flow (r : Ret) : WorldIndependent w d (Ret.flow? r) (Ret.flow? r) := by
  cases r <;> exact fun _ => rfl

theorem wi_functionResult (f : Flow) :
    WorldIndependent w d (Flow.functionResult f) (Flow.functionResult f) := by
  cases f <;> exact fun _ => rfl

/-- A user-visible method is installed on an object this run allocated. A root
object can be sealed by the host, so a write to it is not independent. -/
theorem wi_defineMethod (env : Env) (a home : Addr) (key : PropertyKey) (e : Bool) (kind : MethodKind)
    (f : Func) (own : a.region ≠ 0) :
    WorldIndependent w d (defineMethod env a home key e kind f) (defineMethod env a home key e kind f) := by
  unfold defineMethod
  apply (wi_classMethod w env home key _ f).bind
  intro closure
  exact wi_defineOwn w a key _ own

end Independent

/-- Decompose an independent step along its binds and branches. -/
local macro "independent" : tactic => `(tactic|
  repeat' first
    | exact wi_pure _ _
    | exact wi_val _
    | exact wi_flow _
    | exact wi_lift _ _
    | exact wi_alloc _ _
    | exact wi_writeVar _ _ _ _
    | exact wi_initVar _ _ _ _
    | exact wi_makeFunc _ _ _
    | exact wi_declare _ _ _
    | exact wi_enterBlock _ _
    | exact wi_copyBindings _ _
    | exact wi_initializeObj _ _ _
    | exact wi_createData _ _ _ _ (by assumption)
    | exact wi_defineMethod _ _ _ _ _ _ _ (by assumption)
    | (refine WorldIndependent.bind ?_ (fun _ => ?_))
    | (intro s; rfl)
    | split)

/-- Controls whose own step runs no host operation. -/
def enters : Control → Bool
  | .expr _ e =>
    match e with
    | .var _ | .cls .. | .derived .. | .unary .typeof (.var _) => false
    | _ => true
  | .chain _ (.guard :: _) _ _ false => false
  | .bind _ _ (.array ..) _ | .bindElems .. | .bindRest .. | .forOfNext .. => false
  | .stmt _ (.opaque ..) => false
  | _ => true

theorem wi_enter {w : World} {d : Display} {c : Control} (ok : enters c = true)
    (h₀ : Hooks World.probe) (h : Hooks w) : WorldIndependent w d (enter h₀ c) (enter h c) := by
  cases c with
  | expr env e =>
    cases e with
    | unary op a => cases op <;> cases a <;> first | (cases ok; done) | exact wi_pure _ _
    | _ => first | (cases ok; done) | (unfold enter; independent)
  | stmt env s => cases s <;> first | (cases ok; done) | (unfold enter; independent)
  | bind env kind p v =>
    cases p with
    | name x =>
      cases kind <;> first
        | exact (wi_writeVar w env x v).bind fun _ => wi_pure w _
        | exact (wi_initVar w env x v).bind fun _ => wi_pure w _
    | object => cases v <;> first | exact wi_pure _ _ | exact fun _ => rfl
    | array => cases ok
    | defaultValue => cases v <;> exact wi_pure _ _
  | chain env steps v r short =>
    cases steps with
    | nil => exact wi_pure _ _
    | cons step tail => cases step <;> cases short <;> first | (cases ok; done) | exact wi_pure _ _
  | props env a ps =>
    cases ps with
    | nil => exact wi_pure _ _
    | cons p ps => cases p <;> exact wi_pure _ _
  | members env p c ms =>
    cases ms with
    | nil => exact wi_pure _ _
    | cons m ms => cases m <;> exact wi_pure _ _
  | args _ es => cases es <;> exact wi_pure _ _
  | target _ t => cases t <;> exact wi_pure _ _
  | fields _ _ fs => cases fs <;> exact wi_pure _ _
  | bindProps _ _ ps _ => cases ps <;> exact wi_pure _ _
  | stmts _ ss => cases ss <;> exact wi_pure _ _
  | loop env fresh test update body postTest => cases postTest <;> exact wi_pure _ _
  | forOfTurn => exact (wi_enterBlock _ _).bind fun _ => wi_pure w _
  | ret | raise => exact wi_pure _ _
  | bindElems | bindRest | forOfNext => cases ok

/-- Frames whose resumption runs no host operation, given the delivered result. -/
def resumes (r : Ret) : Frame → Bool
  | .objectDone _ | .arrayDone | .getBase .. | .chainBase .. | .hasKey .. | .deleteBase ..
  | .assignTarget .. | .callCallee .. | .methodBase .. | .newCallee .. | .binaryLeft .. | .seqLeft ..
  | .argTail _ | .targetBase .. | .targetKey _ | .propsRest .. | .propProto _ | .membersCons _
  | .bindPropsRest .. | .bindElemGuard .. | .bindDefault .. | .exprStmt | .declStmt .. | .bindStmt ..
  | .unitNormal | .retStmt | .loopInit .. | .loopBody .. | .loopUpdate .. | .breakScope | .forOfBound ..
  | .labelScope _ | .labelContinue _ | .throwStmt | .catch .. | .finally .. | .afterFinally _
  | .stmtsRest .. => true
  | .assignPut _ (.name _) | .assignPut _ (.frozen _) => true
  | .condTest .. | .iteTest .. | .logicalLeft .. | .loopTest .. | .loopPostTest .. | .unaryOperand _ => !Ret.isHost r
  | .binaryRight op x =>
    match r with
    | .val y => !Val.isHost x && !Val.isHost y && !objectAddition op x y
    | _ => false
  | .assignOpRhs _ (.name _) op x =>
    match r with
    | .val y => !Val.isHost x && !Val.isHost y && !objectAddition op x y
    | _ => false
  | .argHead _ spread _ => !spread
  | .propKey _ a _ | .propValue a _ | .fieldValue _ a .. => a.region != 0
  | _ => false

theorem wi_binary {w : World} {d : Display} {op : BinOp} {x y : Val}
    (ok : (!Val.isHost x && !Val.isHost y && !objectAddition op x y) = true)
    (c₀ : Call World.probe) (c : Call w) :
    WorldIndependent w d (applyBinary c₀ op x y) (applyBinary c op x y) := by
  simp only [Bool.and_eq_true, Bool.not_eq_true'] at ok
  simp only [applyBinary, ok.2, Bool.false_eq_true, ↓reduceIte,
    binop_local ok.1.1 ok.1.2 op w.hostObject World.probe.hostObject]
  exact wi_lift _ _

theorem wi_resume {w : World} {d : Display} {r : Ret} {f : Frame} (ok : resumes r f = true)
    (h₀ : Hooks World.probe) (h : Hooks w) : WorldIndependent w d (resume h₀ r f) (resume h r f) := by
  have test {v : Val} (hv : Ret.isHost (.val v) = false) :
      toBoolean v w.hostObject = toBoolean v World.probe.hostObject := toBoolean_local hv _ _
  cases f with
  | assignPut env ref => cases ref <;> first | (cases ok; done) | (unfold resume putRef; independent)
  | condTest | iteTest | loopTest | loopPostTest =>
    cases r with
    | val v =>
      simp only [resumes, Bool.not_eq_true'] at ok
      simp only [resume, Ret.val?, pure_bind, test ok]
      try unfold loopAdvance
      independent
    | _ => exact fun _ => rfl
  | logicalLeft env op b =>
    cases r with
    | val v =>
      simp only [resumes, Bool.not_eq_true'] at ok
      simp only [resume, Ret.val?, pure_bind, shortCircuits_local ok op w.hostObject World.probe.hostObject]
      independent
    | _ => exact fun _ => rfl
  | unaryOperand op =>
    cases r with
    | val v =>
      simp only [resumes, Bool.not_eq_true'] at ok
      intro t
      have same := unop_local (w := w) (d := d) ok op t
      change (lift (unop (linkState w d t) op v) >>= fun x => give (.val x)) (linkState w d t) = _
      rw [same]
      exact (wi_lift w _).bind (fun _ => wi_pure w _) t
    | _ => exact fun _ => rfl
  | binaryRight op x =>
    cases r with
    | val y =>
      simp only [resume, Ret.val?, pure_bind]
      exact (wi_binary ok _ _).bind fun _ => wi_pure w _
    | _ => (cases ok; done)
  | assignOpRhs env ref op x =>
    cases ref with
    | name z =>
      cases r with
      | val y =>
        simp only [resume, Ret.val?, pure_bind, putRef]
        exact (wi_binary ok _ _).bind fun _ => (wi_writeVar w _ _ _).bind fun _ => wi_pure w _
      | _ => (cases ok; done)
    | _ => (cases ok; done)
  | argHead env spread es =>
    cases spread with
    | true => (cases ok; done)
    | false => unfold resume; independent
  | propKey env a p =>
    have own : a.region ≠ 0 := by simpa [resumes] using ok
    unfold resume toKey
    independent
  | propValue a key =>
    have own : a.region ≠ 0 := by simpa [resumes] using ok
    unfold resume
    independent
  | fieldValue env a key init rest =>
    have own : a.region ≠ 0 := by simpa [resumes] using ok
    unfold resume
    independent
  | loopBody => unfold resume loopAdvance; independent
  | objectDone | propsRest | bindPropsRest | bindElemGuard | unitNormal | forOfBound =>
    cases r <;> exact fun _ => rfl
  | arrayDone | argTail =>
    cases r <;> first | exact fun _ => rfl | exact (wi_alloc w _).bind fun _ => wi_pure w _
  | membersCons => cases r <;> exact fun _ => rfl
  | assignTarget => cases r <;> exact fun _ => rfl
  | _ => first | (cases ok; done) | (unfold resume; independent)

/-- Frames that ignore a throw, and handlers that only bind it. -/
def unwinds : Frame → Bool
  | .bindElemGuard _ _ _ (some _) _ | .forOfTurn .. => false
  | _ => true

theorem wi_unwind {w : World} {d : Display} {f : Frame} (ok : unwinds f = true) (v : Val)
    (h₀ : Hooks World.probe) (h : Hooks w) : WorldIndependent w d (unwind h₀ v f) (unwind h v f) := by
  cases f with
  | bindElemGuard _ _ _ cursor _ => cases cursor <;> first | (cases ok; done) | exact fun _ => rfl
  | «catch» env param handler => cases param <;> (unfold unwind; independent)
  | _ => first | (cases ok; done) | exact wi_pure _ _

/-! ## The interpreter -/

/-- GetValue on a binding. An uninitialized binding throws the realm's own
ReferenceError, which differs between worlds. -/
def read? (env : Env) (x : Name) (s : State World.probe) :
    Search (Run s (fun w => (readVar env x : M w Val))) :=
  match bound : env.vars.lookup x with
  | none => return .ofIndependent fun w d t => by simp only [readVar, bound]; rfl
  | some a =>
    match live : s.cellAt a with
    | some ⟨some v, _⟩ => return ⟨.ok v s, by
        intro w d
        simp only [readVar, bound, M.bind_apply, getState]
        rw [show (linkState w d s).cellAt a = s.cellAt a from rfl, live]
        rfl⟩
    | _ => failure

/-- Get on an own data property of a program object. Getters, proxies,
prototype lookups and realm objects stop: the page can change the realm's
objects before the program starts. -/
def get? (n : Nat) (base key : Val) (s : State World.probe) :
    Search (Run s (fun w => (getProp (Machine.call n) base key : M w Val))) :=
  match base, key with
  | .obj a, .str text =>
    match text.toString? with
    | none => failure
    | some name =>
      if same : a.region ≠ 0 ∧ text = (name : JSString) then
        match found : s.objAt a with
        | none => failure
        | some o =>
          match plain : o.proxy, own : o.props.lookup (.str name) with
          | none, some (.data v _ _ _) => return ⟨.ok v s, fun w d => by
              obtain ⟨_, same⟩ := same
              subst same
              exact getProp_ownData _ (show (linkState w d s).objAt a = some o from found) plain own⟩
          | _, _ => failure
      else failure
  | _, _ => failure

/-- Local closures that run to completion on their own stack. -/
@[expose] def ordinary (f : Func) : Bool :=
  !(f.kind == .classCtor) && !f.kind.isAsync && f.opaqueBody.isNone

private abbrev Calls (n : Nat) := ∀ (s : State World.probe) (f this : Val) (args : List Val),
  Search (Run s (fun w => (Machine.call n f this args : M w Val)))

private def enter? (n : Nat) (c : Control) (s : State World.probe) :
    Search (Run s (fun w => enter (Machine.hooks w n) c)) :=
  if ok : enters c then return .ofIndependent fun w _ => wi_enter ok _ (Machine.hooks w n)
  else
    match c with
    | .expr env (.var x) => do
      return ((← read? env x s).then_ (g := fun _ v => give (.val v)) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | _ => failure

private def resume? (n : Nat) (call : Calls n) (r : Ret) (f : Frame) (s : State World.probe) :
    Search (Run s (fun w => resume (Machine.hooks w n) r f)) :=
  if ok : resumes r f then return .ofIndependent fun w _ => wi_resume ok _ (Machine.hooks w n)
  else
    match f, r with
    | .callArgs callee this, .vals vs => do
      return ((← call s callee this vs).then_ (g := fun _ v => give (.val v)) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | .chainCall env tail value receiver, .vals vs => do
      return ((← call s value receiver vs).then_
        (g := fun _ v => pure (.chain env tail v .undef false, [])) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | .assignOpTarget env op rhs, .ref (.name x) => do
      return ((← read? env x s).then_
        (g := fun _ old => pure (.expr env rhs, [.assignOpRhs env (.name x) op old])) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | .getKey base, .val key => do
      return ((← get? n base key s).then_ (g := fun _ v => give (.val v)) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | .methodKey env base args, .val key => do
      return ((← get? n base key s).then_
        (g := fun _ callee => pure (.args env args, [.callArgs callee base])) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | .chainGet env tail value, .val key => do
      return ((← get? n value key s).then_
        (g := fun _ v => pure (.chain env tail v value false, [])) fun _ w _ => wi_pure w _).cast
        fun _ _ => rfl
    | _, _ => failure

/-- Neither a result nor a throw, which belong to the frame below. -/
@[expose] def evaluates : Control → Bool
  | .ret _ | .raise _ => false
  | _ => true

theorem step_enter {w : World} (h : Hooks w) {c : Control} (ok : evaluates c = true) (k : List Frame) :
    Machine.step h (c, k) = Next.over k <$> guarded (enter h c) := by
  cases c <;> first | rfl | (cases ok; done)

private def finish {m : ∀ w, M w Next} (k : List Frame) (a : Run s m) :
    Run s (fun w => Next.over k <$> guarded (m w)) :=
  ((a.attempt.then_ (g := fun _ r => match r with
      | .ok c => pure c
      | .error v => pure (.raise v, [])) (by rintro (_ | _) w _ <;> exact wi_pure w _)).then_
    (g := fun _ next => pure (Next.over k next)) fun _ w _ => wi_pure w _).cast
      fun _ _ => by rw [map_eq_pure_bind]; rfl

private def step? (n : Nat) (call : Calls n) (s : State World.probe) :
    (c : Config) → Search (Run s (fun w => Machine.step (Machine.hooks w n) c))
  | (.ret r, f :: k) => do return (finish k (← resume? n call r f s)).cast fun _ _ => rfl
  | (.raise v, f :: k) =>
    if ok : unwinds f then
      return (finish k (.ofIndependent fun w _ =>
        wi_unwind ok v (Machine.hooks World.probe n) (Machine.hooks w n))).cast fun _ _ => rfl
    else failure
  | (c, k) =>
    if ok : evaluates c then do
      return (finish k (← enter? n c s)).cast fun w _ => by rw [step_enter _ ok]
    else failure

theorem finished_none {w : World} {c : Config}
    (h : (c.stop? (W := World.probe)).isNone) : c.stop? (W := w) = none := by
  obtain ⟨c, k⟩ := c
  unfold Config.stop? at h ⊢
  have finished : (Config.finished? (W := World.probe) (c, k)).isNone →
      Config.finished? (W := w) (c, k) = none := by
    unfold Config.finished?
    split <;> simp_all
  have paused : (Config.pause? (W := World.probe) (c, k)).isNone →
      Config.pause? (W := w) (c, k) = none := by
    unfold Config.pause?
    split <;> simp_all
  cases hf : Config.finished? (W := World.probe) (c, k) with
  | some r => simp [hf] at h
  | none =>
    cases hp : Config.pause? (W := World.probe) (c, k) with
    | some r => simp [hf, hp] at h
    | none => simp [finished (by simp [hf]), paused (by simp [hp])]

theorem run_step {w : World} {c : Config} (h : c.stop? (W := w) = none) (n : Nat) :
    Machine.run (n+1) c = (Machine.step (Machine.hooks w n) c >>= Machine.run n) := by
  rw [Machine.run, h]
  rfl

mutual

private def call? : (n : Nat) → Calls n
  | 0, _, _, _, _ => return ⟨.fuel, fun _ _ => rfl⟩
  | n+1, s, .obj a, this, args => do
    tick
    match found : s.objAt a with
    | none => failure
    | some o =>
      match plain : o.proxy, code : o.code with
      | none, some (.closure f closed _) =>
        if ok : ordinary f then
          let entry : Run s (fun w => (enterFunction f closed this args : M w Env)) :=
            .ofIndependent fun _ _ => wi_enterFunction f closed this args
          let body ← entry.bind (g := fun w env =>
              (Machine.run n (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult) fun env t => do
            return ((← run? n (.stmts env f.body, []) t).then_ fun r _ _ => wi_flow r).then_
              fun r _ _ => wi_functionResult r
          return body.cast fun w d => by
            simp only [ordinary, Bool.and_eq_true, Bool.not_eq_true', Option.isNone_iff_eq_none] at ok
            rw [Machine.call_local (show (linkState w d s).objAt a = some o from found) plain code
              ok.1.1 ok.2 n this args]
            simp only [suspendingLocalCall, ok.1.2, Bool.false_eq_true, ↓reduceIte, ordinaryCallBody]
        else failure
      | _, _ => failure
  | _+1, _, _, _, _ => failure

private def run? : (n : Nat) → (c : Config) → (s : State World.probe) →
    Search (Run s (fun w => (Machine.run n c : M w Ret)))
  | 0, _, _ => return ⟨.fuel, fun _ _ => rfl⟩
  | _+1, (.ret r, []), s => return ⟨.ok r s, fun _ _ => rfl⟩
  | _+1, (.raise v, []), s => return ⟨.throw v s, fun _ _ => rfl⟩
  | n+1, c, s => do
    tick
    if go : (c.stop? (W := World.probe)).isNone then
      let next ← (← step? n (call? n) s c).bind (g := fun _ c => Machine.run n c) fun c t => run? n c t
      return next.cast fun w _ => by rw [run_step (finished_none go)]
    else failure

end

/-! ## Exact statement budgets -/

/-- Work allowed for one evaluation, across all nested activations. -/
private def work := 50000

/-- The largest fuel bound tried for one statement. -/
private def limit := 4096

private def statement? (s : State World.probe) (u : LinkedUnit) (fuel : Nat) :
    Option (Run s (fun w => (inRegion u.id (execStmt fuel u.env u.stmt) : M w Flow))) := do
  let enter : Run s (fun w => (modifyState fun s => { s with region := u.id+1 } : M w Unit)) :=
    ⟨.ok () {s with region := u.id+1}, fun _ _ => rfl⟩
  let ran ← (enter.bind (g := fun _ _ => do
      let r ← Machine.run fuel (.stmt u.env u.stmt, []) >>= Ret.flow?
      modifyState fun s => { s with region := 0 }
      pure r) fun _ t => do
    return ((← run? fuel (.stmt u.env u.stmt, []) t).then_ fun r _ _ => wi_flow r).then_
      fun r _ _ => WorldIndependent.bind (fun _ => rfl) fun _ => wi_pure _ r).run' work
  return ran.cast fun _ _ => rfl

private def exhausted (s : State World.probe) (u : LinkedUnit) (fuel : Nat) : Bool :=
  match statement? s u fuel with
  | some r => (r.result matches .fuel)
  | none => true

/-- Bisect between a bound that exhausts and one that does not. This only
proposes a boundary; `budget?` checks both sides of it. -/
private def boundary (s : State World.probe) (u : LinkedUnit) : Nat → Nat → Nat → Nat
  | 0, low, _ => low
  | n+1, low, high =>
    if high ≤ low+1 then low
    else
      let mid := (low+high)/2
      if exhausted s u mid then boundary s u n mid high else boundary s u n low mid

/-- Any statement that completes from `s` without consulting the host has the
same threshold and post-state in every world. -/
def budget? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) := do
  let full ← statement? s u limit
  guard (full.result matches .ok .normal _)
  let k := boundary s u 16 0 limit
  let short ← statement? s u k
  let done ← statement? s u (k+1)
  match low : short.result, high : done.result with
  | .fuel, .ok .normal next =>
    return ⟨k+1, next, fun fuel w _ d =>
      Suspending.resultAtBoundary (k := k)
        (run := fun n => inRegion u.id (execStmt n u.env u.stmt) (linkState w d s))
        (fun le => Suspending.unitStep_le le _ _ _ _)
        (by rw [short.transfers, low]; rfl) (by rw [done.transfers, high]; rfl) fuel⟩
  | _, _ => none

end Debundle.Checker.HostFree

end
