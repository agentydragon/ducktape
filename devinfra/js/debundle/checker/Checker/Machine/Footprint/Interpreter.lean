module

public import Checker.Machine.Footprint.Classes
import EsmSplit.CoreJS.Machine.MachineCall

public section

/-! The footprint of a machine run, found by following `Machine.run`.

Each transition is either blind to the state or one of the store operations
of `Footprint.Run`. A transition outside both groups gives no footprint, so
every operation that could consult the host is refused, whatever statement
or function body it appears in. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.Machine HostFree

variable {s : State World.probe}

/-! ## Transitions that ignore the state -/

/-- Controls that only push work: their step is one fixed configuration. -/
def quietEnter : Control → Bool
  | .expr _ e =>
    match e with
    | .undef | .null | .bool _ | .num _ | .str _ | .host _ | .this | .arr _ | .get .. | .chain .. | .assign ..
    | .assignOp .. | .call .. | .callMethod .. | .binary .. | .logical .. | .cond .. | .seq .. => true
    | .unary op a => !(op matches .typeof) || !(a matches .var _)
    | _ => false
  | .args .. | .target .. | .props .. | .members .. | .stmts .. => true
  | .chain _ (.guard :: _) _ _ false => false
  | .chain .. => true
  | .stmt _ s =>
    match s with
    | .expr _ | .decl .. | .varDecl _ | .funDecl _ | .ret _ | .ite .. | .breakScope _ | .brk | .cont | .breakTo _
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

/-- Only `typeof` looks at the state, and only for an object. -/
def plainOperand (op : UnOp) (v : Val) : Bool :=
  !Val.isHost v && (!(op matches .typeof) || !(v matches .obj _))

def hostless : Ret → Bool
  | .val v => !Val.isHost v
  | _ => false

def quietResume (r : Ret) : Frame → Bool
  | .objectDone _ | .getBase .. | .chainBase .. | .assignTarget .. | .callCallee .. | .methodBase .. | .binaryLeft ..
  | .seqLeft .. | .argTail _ | .targetBase .. | .targetKey _ | .propsRest .. | .exprStmt | .retStmt | .breakScope
  | .membersCons _ | .labelScope _ | .labelContinue _ | .throwStmt | .catch .. | .finally .. | .afterFinally _ | .stmtsRest .. => true
  | .propKey _ _ (.init ..) => true
  | .condTest .. | .iteTest .. | .logicalLeft .. => hostless r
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
  simp only [plainOperand, Bool.and_eq_true, Bool.not_eq_true'] at ok
  have local_ := toBoolean_local ok.1 w.hostObject World.probe.hostObject
  cases op with
  | not => simp only [unop, local_]
  | typeof => cases v <;> first | rfl | (simp at ok; done) | (have := ok.1; simp [Val.isHost] at this)
  | _ => rfl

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
  have test {v : Val} (hv : hostless (.val v) = true) :
      toBoolean v w.hostObject = toBoolean v World.probe.hostObject :=
    toBoolean_local (by simpa [hostless] using hv) _ _
  cases f with
  | condTest | iteTest =>
    cases r with
    | val v =>
      simp only [resume, Ret.val?, pure_bind, test ok]
      blind
    | _ => cases ok
  | logicalLeft env op b =>
    cases r with
    | val v =>
      simp only [resume, Ret.val?, pure_bind,
        shortCircuits_local (by simpa [quietResume, hostless] using ok) op w.hostObject World.probe.hostObject]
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
  | objectDone | getBase | chainBase | assignTarget | callCallee | methodBase | binaryLeft | seqLeft | argTail
  | targetBase | targetKey | propsRest | membersCons | exprStmt | retStmt | breakScope | labelScope | labelContinue | throwStmt
  | «catch» | «finally» | afterFinally | stmtsRest =>
    cases r <;> (simp only [resume, Ret.val?, Ret.vals?, Ret.ref?, Ret.unit?, Ret.flow?, Ret.keys?, mismatch, give]; blind)
  | _ => cases ok

/-- Frames that drop a throw, and handlers without a parameter. -/
def quietUnwind : Frame → Bool
  | .catch _ (some _) _ | .bindElemGuard _ _ _ (some _) _ | .forOfTurn .. => false
  | _ => true

theorem blind_unwind {w : World} {f : Frame} (ok : quietUnwind f = true) (v : Val) (h₀ : Hooks World.probe)
    (h : Hooks w) : Blind (unwind h₀ v f) (unwind h v f) := by
  cases f with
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

private abbrev Calls (n : Nat) := ∀ (s : State World.probe) (f this : Val) (args : List Val),
  Search (Run s (fun w => (Machine.call n f this args : M w Val)))

private def selfScope? (env : Env) (self : Bool) (name : Name) :
    Search (Run s (fun w => (selfScope env self name : M w Env))) :=
  Run.branch (fun _ => declare? env _) (fun _ => return .ret env)

private def give? {m : ∀ w, M w Val} (a : Run s m) :
    Search (Run s (fun w => m w >>= fun v => (give (.val v) : M w Next))) :=
  a.then_ (g := fun w v => (give (.val v) : M w Next)) fun _ _ => blind_pure _

private def done? (r : Ret) {m : ∀ w, M w Unit} (a : Run s m) :
    Search (Run s (fun w => m w >>= fun _ => (give r : M w Next))) :=
  a.then_ (g := fun w _ => (give r : M w Next)) fun _ _ => blind_pure _

private def enter? (n : Nat) (c : Control) (s : State World.probe) :
    Search (Run s (fun w => enter (Machine.hooks w n) c)) :=
  if ok : quietEnter c then Run.ofBlind fun w => blind_enter ok _ (Machine.hooks w n)
  else
    match c with
    | .expr env (.var x) => do return (← give? (← readVar? env x)).cast fun _ _ _ _ => rfl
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
    | .stmt env (.block ss) => do
      return (← (← enterBlock? env ss).then_ (g := fun w env => (pure (.stmts env ss, []) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | _ => failure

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

private def resume? (n : Nat) (call : Calls n) (eval : Evals n) (r : Ret) (f : Frame) (s : State World.probe) :
    Search (Run s (fun w => resume (Machine.hooks w n) r f)) :=
  if ok : quietResume r f then Run.ofBlind fun w => blind_resume ok _ (Machine.hooks w n)
  else
    match f, r with
    | .arrayDone, .vals vs => do
      return (← (← alloc? (arrayObject vs)).then_ (g := fun w a => (give (.val (.obj a)) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .primArgs (.sparseArray holes), .vals vs => do
      return (← (← alloc? (sparseArrayObject holes vs)).then_ (g := fun w a => (give (.val (.obj a)) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => by
          simp only [resume, Ret.vals?, prim, map_eq_pure_bind, bind_assoc, pure_bind]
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
      return (← done? (.val v) (← setOwn? n base key v)).cast fun _ _ _ _ => rfl
    | .assignOpTarget env op rhs, .ref (.prop base key) => do
      return (← (← getOwn? n base key).then_
        (g := fun w old => (pure (.expr env rhs, [.assignOpRhs env (.prop base key) op old]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .assignOpRhs _ (.prop base key) op old, .val y =>
      if ok : plainOperands op old y then do
        let value : Run s (fun w => (applyBinary (Machine.call n) op old y : M w Val)) ←
          Run.ofBlind fun _ => blind_binary ok _ _
        return (← value.bind (g := fun w v => (do setProp (Machine.call n) base key v; give (.val v) : M w Next)) fun v => do
          done? (.val v) (← setOwn? n base key v)).cast fun _ _ _ _ => rfl
      else failure
    | .declStmt env kind x, .val v => do
      let store : Run s (fun w => (if kind == .var then writeVar env x v else initVar env x v : M w Unit)) ←
        Run.branch (fun _ => writeVar? env x v) (fun _ => initVar? env x v)
      return (← done? (.flow .normal) store).cast fun _ _ _ _ => by cases kind <;> rfl
    | .assignPut env (.name x), .val v => do
      return (← done? (.val v) (← writeVar? env x v)).cast fun _ _ _ _ => rfl
    | .assignOpTarget env op rhs, .ref (.name x) => do
      return (← (← readVar? env x).then_
        (g := fun w old => (pure (.expr env rhs, [.assignOpRhs env (.name x) op old]) : M w Next))
        fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | .assignOpRhs env (.name x) op old, .val y =>
      if ok : plainOperands op old y then do
        let value : Run s (fun w => (applyBinary (Machine.call n) op old y : M w Val)) ←
          Run.ofBlind fun _ => blind_binary ok _ _
        return (← value.bind (g := fun w v => (do writeVar env x v; give (.val v) : M w Next)) fun v => do
          done? (.val v) (← writeVar? env x v)).cast fun _ _ _ _ => rfl
      else failure
    | .propValue a key, .val v =>
      if own : a.region ≠ 0 then do
        return (← done? .unit (← createData? a key v own)).cast fun _ _ _ _ => rfl
      else failure
    | .callArgs callee this, .vals vs => do
      return (← give? (← call s callee this vs)).cast fun _ _ _ _ => rfl
    | .chainCall env tail value receiver, .vals vs => do
      return (← (← call s value receiver vs).then_
        (g := fun w v => (pure (.chain env tail v .undef false, []) : M w Next)) fun _ _ => blind_pure _).cast
        fun _ _ _ _ => rfl
    | .getKey base, .val key => do
      return (← give? (← getOwn? n base key)).cast fun _ _ _ _ => rfl
    | .methodKey env base args, .val key => do
      return (← (← getOwn? n base key).then_
        (g := fun w callee => (pure (.args env args, [.callArgs callee base]) : M w Next)) fun _ _ => blind_pure _).cast
        fun _ _ _ _ => rfl
    | .chainGet env tail value, .val key => do
      return (← (← getOwn? n value key).then_
        (g := fun w v => (pure (.chain env tail v value false, []) : M w Next)) fun _ _ => blind_pure _).cast
        fun _ _ _ _ => rfl
    | _, _ => failure

private def unwind? (n : Nat) (v : Val) (f : Frame) (s : State World.probe) :
    Search (Run s (fun w => unwind (Machine.hooks w n) v f)) :=
  if ok : quietUnwind f then Run.ofBlind fun w => blind_unwind ok v _ (Machine.hooks w n)
  else
    match f with
    | .catch env (some x) handler => do
      return (← (← declare? env [(x, { value := some v, mutable := true })]).then_
        (g := fun w env => (pure (.stmt env handler, []) : M w Next)) fun _ _ => blind_pure _).cast fun _ _ _ _ => rfl
    | _ => failure

private def finish {m : ∀ w, M w Next} (k : List Frame) (a : Run s m) :
    Search (Run s (fun w => Next.over k <$> guarded (m w))) := do
  let caught ← a.attempt.then_ (g := fun w r => (match r with
      | .ok c => pure c
      | .error v => pure (.raise v, []) : M w Next)) (by rintro (_ | _) w <;> exact blind_pure _)
  return (← caught.then_ (g := fun w next => (pure (Next.over k next) : M w Config)) fun _ _ => blind_pure _).cast
    fun _ _ _ _ => by rw [map_eq_pure_bind]; rfl

private def step? (n : Nat) (call : Calls n) (eval : Evals n) (s : State World.probe) :
    (c : Config) → Search (Run s (fun w => Machine.step (Machine.hooks w n) c))
  | (.ret r, f :: k) => do return (← finish k (← resume? n call eval r f s)).cast fun _ _ _ _ => rfl
  | (.raise v, f :: k) => do return (← finish k (← unwind? n v f s)).cast fun _ _ _ _ => rfl
  | (c, k) =>
    if ok : evaluates c then do
      return (← finish k (← enter? n c s)).cast fun w _ _ _ => by rw [step_enter _ ok]
    else failure

mutual

private def call? : (n : Nat) → Calls n
  | 0, _, _, _, _ => return ⟨[], [], .fuel, fun _ _ _ _ => ⟨trivial, rfl⟩⟩
  | n+1, s, .obj a, this, args => do
    tick
    match found : s.objAt a with
    | none => failure
    | some o =>
      match plain : o.proxy, code : o.code with
      | none, some (.closure f closed _) =>
        if ok : ordinary f then
          let body ← (← enterFunction? (s := s) f closed this args).bind (g := fun w env =>
              ((Machine.run n (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult : M w Val)) fun env => do
            let ran ← run? n (.stmts env f.body, []) _
            (← ran.then_ fun r _ => blind_flow r).then_ fun r _ => blind_result r
          return ⟨merge [.object a] body.reads, body.edits, body.outcome, fun w t region agree => by
            have here := (agree.object (a := a) (mem_merge.mpr (.inl (by simp)))).trans found
            obtain ⟨fits, same⟩ := body.runs w t region (agree.mono fun p mem => mem_merge.mpr (.inr mem))
            refine ⟨fits, .trans ?_ same⟩
            simp only [ordinary, Bool.and_eq_true, Bool.not_eq_true', Option.isNone_iff_eq_none] at ok
            rw [Machine.call_local here plain code ok.1.1 ok.2 n this args]
            simp only [suspendingLocalCall, ok.1.2, Bool.false_eq_true, ↓reduceIte, ordinaryCallBody]⟩
        else failure
      | _, _ => failure
  | _+1, _, _, _, _ => failure

private def run? : (n : Nat) → (c : Config) → (s : State World.probe) →
    Search (Run s (fun w => (Machine.run n c : M w Ret)))
  | 0, _, _ => return ⟨[], [], .fuel, fun _ _ _ _ => ⟨trivial, rfl⟩⟩
  | _+1, (.ret r, []), _ => return ⟨[], [], .ok r, fun _ _ _ _ => ⟨trivial, rfl⟩⟩
  | _+1, (.raise v, []), _ => return ⟨[], [], .throw v, fun _ _ _ _ => ⟨trivial, rfl⟩⟩
  | n+1, c, s => do
    tick
    if go : (c.stop? (W := World.probe)).isNone then
      let next ← (← step? n (call? n) (fun s env e => do
        (← run? n (.expr env e, []) s).then_ fun r _ => blind_val r) s c).bind (g := fun w c => (Machine.run n c : M w Ret)) fun c => run? n c _
      return next.cast fun w _ _ _ => by rw [run_step (finished_none go)]
    else failure

end

/-- The footprint of one statement at one fuel bound. -/
def statement? (fuel : Nat) (env : Env) (stmt : Stmt) (s : State World.probe) :
    Search (Run s (fun w => (Machine.execStmt fuel env stmt : M w Flow))) := do
  (← run? fuel (.stmt env stmt, []) s).then_ fun r _ => blind_flow r

end Debundle.Checker.Footprint
end
