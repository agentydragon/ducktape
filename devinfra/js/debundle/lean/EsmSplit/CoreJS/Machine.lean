module

public import EsmSplit.CoreJS.AsyncPrefix
public import EsmSplit.CoreJS.CallDispatch
public import EsmSplit.CoreJS.Iterator
public import EsmSplit.CoreJS.Runtime.EvaluatorOps
public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

/-!
# CoreJS: the frame-stack machine

The evaluator of `Eval.lean` as a machine. A configuration is a control (what to evaluate next, a result, or a
throw) and a stack of frames, one for each evaluation context that waits for a result. `step` takes one step;
`run n` takes at most `n` steps.

The stack holds one function activation. A call of another function runs that function's body on a machine of its
own (`call`), with the remaining bound. So do the code paths that call back into JavaScript from the runtime
(getters, proxy traps, iterator methods, `valueOf`). `await` and `yield` suspend only up to the boundary of their own
function, so one activation's stack is all that a suspended activation has to keep.

Each rule does what the matching rule of `Eval.lean` does, in the same order, using the same runtime operations.
The bound differs: `Eval.lean` bounds the depth of the evaluation, the machine the number of steps.

A machine that `suspends` also pauses an async function's activation at any `await` (`Config.pause?`). Its frames
become the awaited promise's handlers (`Code.awaitContinuation`), which a job resumes, and `runProgram` runs the
queued jobs once the program's statements have run. The synchronous evaluator
leaves jobs queued. Its remaining comparison with the non-suspending mode
in `MachineSound.lean` supports the shared-fragment startup check. Use
`SuspendingEquivalence.lean` to compare production runs and their pending jobs.
-/

namespace CoreJS.Machine

variable {W : World}


/-- What a step needs from the rest of the machine: a call, a construction and a conversation with the world, each
on a machine of its own, and expressions that run in an activation of their own (a class's static initializers). -/
structure Hooks (W : World) where
  call : Call W
  construct : Val → Val → List Val → M W Val
  converse : Nat → List (Option Addr) → Told → M W Val
  expr : Env → Expr → M W Val
  /-- The bound for runtime loops that the evaluator bounds by its own (iterator draining). -/
  fuel : Nat

def mismatch {α : Type} : M W α :=
  unknown "model: a machine frame received a result of the wrong kind"

def Ret.val? : Ret → M W Val
  | .val v => pure v
  | _ => mismatch

def Ret.vals? : Ret → M W (List Val)
  | .vals vs => pure vs
  | _ => mismatch

def Ret.ref? : Ret → M W Ref
  | .ref r => pure r
  | _ => mismatch

def Ret.unit? : Ret → M W Unit
  | .unit => pure ()
  | _ => mismatch

def Ret.flow? : Ret → M W Flow
  | .flow f => pure f
  | _ => mismatch

def Ret.keys? : Ret → M W (List (Bool × PropertyKey))
  | .keys ks => pure ks
  | _ => mismatch

/-- What one step leaves above the frames it did not touch: a control and the frames it pushed, the innermost
first. -/
abbrev Next := Control × List Frame

/-- A throw of `m` becomes the control. -/
def guarded (m : M W Next) : M W Next := do
  match ← attempt m with
  | .ok c => pure c
  | .error v => pure (.raise v, [])

def give (r : Ret) : M W Next :=
  pure (.ret r, [])

/-- `next` over the frames `k`. -/
def Next.over (k : List Frame) (next : Next) : Config :=
  (next.1, next.2 ++ k)

/-- `buildBaseClass` up to its members: the prototype and the class, and the class's scope. -/
def baseClassStart (env : Env) (name : DisplayName) (ctor : Func) (members : List ClassMember) :
    M W (Addr × Addr × Env) := do
  let proto ← alloc { proto := some objectProto, props := [] }
  let closed := { env with home := some proto }.capture (ctor.free ++ freeMembers members)
  let c ←
    alloc
        { proto := some functionProto, code := some (.closure ctor closed []),
          props :=
            [("length", .data (.num (Float.ofNat ctor.length)) false false true),
              ("name", name.property),
              ("prototype", .data (.obj proto) false false false)] }
  initializeObj proto fun o => { o with props := [("constructor", .data (.obj c) true false true)] }
  pure (proto, c, closed)

/-- `buildBaseClass` after its members, whose field keys are `keys`. -/
def baseClassFinish (eval : Env → Expr → M W Val) (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) (c : Addr) (closed : Env) (keys : List (Bool × PropertyKey)) : M W Val := do
  let fields := keys.zip (fieldInits members)
  let perInstance :=
    fields.filterMap fun ((static, k), init) => if static then none else some (k, init)
  modifyObj c fun o => { o with code := some (.closure ctor closed perInstance) }
  initSelf env self name.spelling (.obj c)
  evalStaticInitializers
      (eval
        { env with
          this := .obj c, home := some c })
      c (staticInitializers members keys)
  pure (.obj c)

/-- `finishDerived` up to its members. -/
def derivedClassStart (env : Env) (name : DisplayName) (parents : Addr × Option Addr)
    (ctor : Option (List Stmt × SuperCall × Func)) : M W (Addr × Addr × Env) := do
  let proto ← alloc { proto := parents.2, props := [] }
  let ctorEnv := { env with home := some proto }
  let (code, arity) := derivedCtorCode ctorEnv ctor []
  let c ←
    alloc
        { proto := some parents.1, code := some code,
          props :=
            [("length", .data (.num (Float.ofNat arity)) false false true),
              ("name", name.property),
              ("prototype", .data (.obj proto) false false false)] }
  initializeObj proto fun o => { o with props := [("constructor", .data (.obj c) true false true)] }
  pure (proto, c, ctorEnv)

/-- `finishDerived` after its members, with the static initializers of `evalExpr`'s `derived` rule. -/
def derivedClassFinish (eval : Env → Expr → M W Val) (env : Env) (name : DisplayName) (self : Bool)
    (members : List ClassMember) (ctor : Option (List Stmt × SuperCall × Func)) (c : Addr) (ctorEnv : Env)
    (keys : List (Bool × PropertyKey)) : M W Val := do
  let fields :=
    (keys.zip (fieldInits members)).filterMap fun ((static, k), init) =>
      if static then none else some (k, init)
  (if fields.isEmpty then pure ()
      else modifyObj c fun o => { o with code := some (derivedCtorCode ctorEnv ctor fields).1 }) >>=
      fun _ => do
      initSelf env self name.spelling (.obj c)
      evalStaticInitializers
        (eval
          { env with
            this := .obj c, home := some c })
        c (staticInitializers members keys)
      pure (.obj c)

/-- The next turn of a loop after its body or post-test: fresh `let` bindings, then the update. -/
def loopAdvance (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt)
    (postTest : Bool) : M W Next := do
  let env ← copyBindings env fresh
  pure (.expr env update, [.loopUpdate env fresh test update body postTest])

/-- Start evaluating a control. -/
def enter (h : Hooks W) : Control → M W Next
  | .expr env e =>
    match e with
    | .undef => give (.val .undef)
    | .null => give (.val .null)
    | .bool b => give (.val (.bool b))
    | .num x => give (.val (.num x))
    | .str s => give (.val (.str s))
    | .regexp data => do give (.val (.obj (← alloc (regexpObject data))))
    | .var x => do give (.val (← readVar env x))
    | .host name => give (.val (.host name))
    | .this => give (.val env.this)
    | .func f => do give (.val (← makeFunc env f))
    | .obj props => do
      let a ← alloc { proto := some objectProto, props := [] }
      pure (.props env a props, [.objectDone a])
    | .arr elems => pure (.args env elems, [.arrayDone])
    | .spreadArg _ => unknown "spread outside an element or argument list"
    | .cls name self ctor members => do
      let env ← selfScope env self name.spelling
      let (proto, c, closed) ← baseClassStart env name ctor members
      pure (.members env proto c members, [.baseClassMembers env name self ctor members c closed])
    | .derived name self parent members ctor => do
      let env ← selfScope env self name.spelling
      pure (.expr env parent, [.derivedParent env name self members ctor])
    | .get o key => pure (.expr env o, [.getBase env key])
    | .getSuper key => pure (.expr env key, [.superGetKey env])
    | .chain base steps superReceiver => pure (.expr env base, [.chainBase env steps superReceiver])
    | .hasProp key o => pure (.expr env key, [.hasKey env o])
    | .delete o key => pure (.expr env o, [.deleteBase env key])
    | .assign t rhs => pure (.target env t, [.assignTarget env rhs])
    | .assignOp t op rhs => pure (.target env t, [.assignOpTarget env op rhs])
    | .assignLogical t op rhs => pure (.target env t, [.assignLogicalTarget env op rhs])
    | .update t inc pre => pure (.target env t, [.updateTarget env inc pre])
    | .call f args => pure (.expr env f, [.callCallee env args])
    | .callMethod o key args => pure (.expr env o, [.methodBase env key args])
    | .callSuper key args => pure (.expr env key, [.superCallKey env args])
    | .new f args => pure (.expr env f, [.newCallee env args])
    | .prim p args => pure (.args env args, [.primArgs p])
    | .unary .typeof (.var x) =>
      if (env.vars.lookup x).isNone then give (.val (.str "undefined"))
      else do
        let v ← readVar env x
        give (.val (← lift (unop (← getState) .typeof v)))
    | .unary op a => pure (.expr env a, [.unaryOperand op])
    | .binary op a b => pure (.expr env a, [.binaryLeft env op b])
    | .logical op a b => pure (.expr env a, [.logicalLeft env op b])
    | .cond c t e => pure (.expr env c, [.condTest env t e])
    | .seq a b => pure (.expr env a, [.seqLeft env b])
  | .args _ [] => give (.vals [])
  | .args env (e :: es) =>
    let (spread, operand) := e.argument
    pure (.expr env operand, [.argHead env spread es])
  | .target _ (.var x) => give (.ref (.name x))
  | .target _ (.frozen x) => give (.ref (.frozen x))
  | .target env (.member o key) => pure (.expr env o, [.targetBase env key])
  | .target env (.superMember key) => pure (.expr env key, [.targetSuperKey env])
  | .props _ _ [] => give .unit
  | .props env a (p :: ps) =>
    let rest : Frame := .propsRest env a ps
    match p with
    | .init key v => pure (.expr env key, [.propKey env a (.init key v), rest])
    | .method key f => pure (.expr env key, [.propKey env a (.method key f), rest])
    | .getter key f => pure (.expr env key, [.propKey env a (.getter key f), rest])
    | .setter key f => pure (.expr env key, [.propKey env a (.setter key f), rest])
    | .spread source excluded => pure (.expr env source, [.propSpread a excluded, rest])
    | .proto v => pure (.expr env v, [.propProto a, rest])
  | .members _ _ _ [] => give (.keys [])
  | .members env proto c (m :: ms) =>
    match m with
    | .method _ key _ | .getter _ key _ | .setter _ key _ | .field _ key _ =>
      pure (.expr env key, [.memberKey env proto c m ms])
    | .staticBlock _ => pure (.members env proto c ms, [.membersCons none])
  | .fields _ _ [] => give .unit
  | .fields env a ((key, init) :: rest) => pure (.expr env init, [.fieldValue env a key init rest])
  | .chain _ [] value _ _ => give (.val value)
  | .chain env (.boundary :: tail) value receiver _ => pure (.chain env tail value receiver false, [])
  | .chain env (_ :: tail) value receiver true => pure (.chain env tail value receiver true, [])
  | .chain env (.guard :: tail) value receiver false => do
    if ← lift (shortCircuits .nullish value W.hostObject) then
      pure (.chain env tail value receiver false, [])
    else
      pure (.chain env tail .undef .undef true, [])
  | .chain env (.get key :: tail) value _ false => pure (.expr env key, [.chainGet env tail value])
  | .chain env (.call argv :: tail) value receiver false =>
    pure (.args env argv, [.chainCall env tail value receiver])
  | .bind env kind (.name x) value => do
    if kind == .var then writeVar env x value else initVar env x value
    give .unit
  | .bind env kind (.object props) value =>
    match value with
    | .undef | .null => throwErr .type "cannot destructure undefined or null"
    | _ => pure (.bindProps env kind props value, [])
  | .bind env kind (.array elements rest) value => do
    let cursor ← getIterator h.call value
    pure (.bindElems env kind elements (some cursor) rest, [])
  | .bind env kind (.defaultValue target init) value =>
    if let .undef := value then
      pure (.expr env init, [.bindDefault env kind target])
    else
      pure (.bind env kind target value, [])
  | .bindProps _ _ [] _ => give .unit
  | .bindProps env kind ((key, field) :: rest) value =>
    pure (.expr env key, [.bindPropKey env kind field rest value])
  | .bindElems env kind [] cursor rest => pure (.bindRest env kind cursor rest, [])
  | .bindElems env kind (pattern :: elements) cursor rest => do
    let result ← cursor.elim (pure none) (fun cursor => iteratorStep h.call cursor pattern.isSome)
    let value := (result.map Prod.fst).getD .undef
    let next := result.map Prod.snd
    match pattern with
    | none => pure (.bindElems env kind elements next rest, [])
    | some p => pure (.bind env kind p value, [.bindElemGuard env kind elements next rest])
  | .bindRest _ _ none none => give .unit
  | .bindRest _ _ (some cursor) none => do
    iteratorClose h.call cursor (.ok ())
    give .unit
  | .bindRest env kind next (some p) => do
    let values ← next.elim (pure []) (collectIterator h.call h.fuel)
    pure (.bind env kind p (.obj (← alloc (arrayObject values))), [])
  | .stmt env s =>
    match s with
    | .expr e => pure (.expr env e, [.exprStmt])
    | .decl kind x e => pure (.expr env e, [.declStmt env kind x])
    | .bind kind pattern e => pure (.expr env e, [.bindStmt env kind pattern])
    | .varDecl _ | .funDecl _ => give (.flow .normal)
    | .ret e => pure (.expr env e, [.retStmt])
    | .ite c t e => pure (.expr env c, [.iteTest env t e])
    | .block ss => do pure (.stmts (← enterBlock env ss) ss, [])
    | .loop init test update body postTest => do
      let env ← enterBlock env init
      pure (.stmts env init, [.loopInit env init test update body postTest])
    | .breakScope body => pure (.stmt env body, [.breakScope])
    | .forOf kind pattern source body => do
      let sourceEnv ← enterBlock env [Stmt.bind kind pattern .undef]
      pure (.expr sourceEnv source, [.forOfSource env kind pattern body])
    | .brk => give (.flow .brk)
    | .cont => give (.flow .cont)
    | .breakTo label => give (.flow (.breakTo label))
    | .continueTo label => give (.flow (.continueTo label))
    | .labelScope label body => pure (.stmt env body, [.labelScope label])
    | .labelContinue label body => pure (.stmt env body, [.labelContinue label])
    | .throw e => pure (.expr env e, [.throwStmt])
    | .tryCatch body param handler => pure (.stmt env body, [.catch env param handler])
    | .tryFinally body finalizer => pure (.stmt env body, [.finally env finalizer])
    | .opaque code decls funs free .world => do
      let _ ←
        h.converse code (opaqueCells env decls funs free)
            (.run code 0 (.prim .undef) (← toW env.this) [] false)
      give (.flow .normal)
    | .opaque code decls funs free (.closures fns) => do
      initClosures code (opaqueCells env decls funs free) env decls fns (funs.length + 1)
      give (.flow .normal)
  | .stmts _ [] => give (.flow .normal)
  | .stmts env (s :: ss) => pure (.stmt env s, [.stmtsRest env ss])
  | .loop env fresh test update body postTest =>
    if postTest then
      pure (.stmt env body, [.loopBody env fresh test update body postTest])
    else
      pure (.expr env test, [.loopTest env fresh test update body postTest])
  | .forOfNext env kind pattern body cursor => do
    let some (value, next) ← iteratorStep h.call cursor | give (.flow .normal)
    pure (.forOfTurn env kind pattern body value, [.forOfTurn env kind pattern body next])
  | .forOfTurn env kind pattern body value => do
    let iterationEnv ← enterBlock env [Stmt.bind kind pattern .undef]
    pure (.bind iterationEnv kind pattern value, [.forOfBound iterationEnv body])
  | .ret r => give r
  | .raise v => pure (.raise v, [])

/-- Hand the result `r` to the frame `f`. -/
def resume (h : Hooks W) (r : Ret) : Frame → M W Next
  | .objectDone a => do r.unit?; give (.val (.obj a))
  | .arrayDone => do give (.val (.obj (← alloc (arrayObject (← r.vals?)))))
  | .baseClassMembers env name self ctor members c closed => do
    give (.val (← baseClassFinish h.expr env name self ctor members c closed (← r.keys?)))
  | .derivedParent env name self members ctor => do
    let parents ← classParents h.call (← r.val?)
    let (proto, c, ctorEnv) ← derivedClassStart env name parents ctor
    pure (.members env proto c members, [.derivedMembers env name self members ctor c ctorEnv])
  | .derivedMembers env name self members ctor c ctorEnv => do
    give (.val (← derivedClassFinish h.expr env name self members ctor c ctorEnv (← r.keys?)))
  | .getBase env key => do pure (.expr env key, [.getKey (← r.val?)])
  | .getKey base => do give (.val (← getProp h.call base (← r.val?)))
  | .superGetKey env => do give (.val (← getSuperProp h.call env.home env.this (← r.val?)))
  | .chainBase env steps superReceiver => do
    pure (.chain env steps (← r.val?) (if superReceiver then env.this else .undef) false, [])
  | .chainGet env tail value => do
    let property ← getProp h.call value (← r.val?)
    pure (.chain env tail property value false, [])
  | .chainCall env tail value receiver => do
    let result ← h.call value receiver (← r.vals?)
    pure (.chain env tail result .undef false, [])
  | .hasKey env o => do pure (.expr env o, [.hasBase (← r.val?)])
  | .hasBase key => do give (.val (← hasProp key (← r.val?)))
  | .deleteBase env key => do pure (.expr env key, [.deleteKey (← r.val?)])
  | .deleteKey base => do give (.val (← deleteProp base (← r.val?)))
  | .assignTarget env rhs => do pure (.expr env rhs, [.assignPut env (← r.ref?)])
  | .assignPut env ref => do
    let v ← r.val?
    putRef h.call env ref v
    give (.val v)
  | .assignOpTarget env op rhs => do
    let ref ← r.ref?
    let old ← getRef h.call env ref
    pure (.expr env rhs, [.assignOpRhs env ref op old])
  | .assignOpRhs env ref op old => do
    let v ← applyBinary h.call op old (← r.val?)
    putRef h.call env ref v
    give (.val v)
  | .assignLogicalTarget env op rhs => do
    let ref ← r.ref?
    let old ← getRef h.call env ref
    if ← lift (shortCircuits op old W.hostObject) then
      give (.val old)
    else
      pure (.expr env rhs, [.assignPut env ref])
  | .updateTarget env inc pre => do
    let ref ← r.ref?
    match ← getRef h.call env ref with
    | .bigint old =>
      let new := if inc then old + 1 else old - 1
      putRef h.call env ref (.bigint new)
      give (.val (.bigint (if pre then new else old)))
    | v =>
      let old ← lift (toNumber v)
      let new := if inc then old + 1.0 else old - 1.0
      putRef h.call env ref (.num new)
      give (.val (.num (if pre then new else old)))
  | .callCallee env args => do pure (.args env args, [.callArgs (← r.val?) .undef])
  | .callArgs callee this => do give (.val (← h.call callee this (← r.vals?)))
  | .methodBase env key args => do pure (.expr env key, [.methodKey env (← r.val?) args])
  | .methodKey env base args => do
    let callee ← getProp h.call base (← r.val?)
    pure (.args env args, [.callArgs callee base])
  | .superCallKey env args => do
    let callee ← getSuperProp h.call env.home env.this (← r.val?)
    pure (.args env args, [.callArgs callee env.this])
  | .newCallee env args => do pure (.args env args, [.newArgs (← r.val?)])
  | .newArgs callee => do give (.val (← h.construct callee callee (← r.vals?)))
  | .primArgs p => do give (.val (← prim h.call p (← r.vals?)))
  | .unaryOperand op => do
    let v ← r.val?
    give (.val (← lift (unop (← getState) op v)))
  | .binaryLeft env op b => do pure (.expr env b, [.binaryRight op (← r.val?)])
  | .binaryRight op x => do give (.val (← applyBinary h.call op x (← r.val?)))
  | .logicalLeft env op b => do
    let x ← r.val?
    if ← lift (shortCircuits op x W.hostObject) then give (.val x) else pure (.expr env b, [])
  | .condTest env t e => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then pure (.expr env t, []) else pure (.expr env e, [])
  | .seqLeft env b => do
    let _ ← r.val?
    pure (.expr env b, [])
  | .argHead env spread es => do
    let v ← r.val?
    let values ← if spread then iteratorValues h.fuel h.call v else pure [v]
    pure (.args env es, [.argTail values])
  | .argTail vs => do give (.vals (vs ++ (← r.vals?)))
  | .targetBase env key => do pure (.expr env key, [.targetKey (← r.val?)])
  | .targetKey base => do give (.ref (.prop base (← r.val?)))
  | .targetSuperKey env => do
    let key ← r.val?
    let some home := env.home | unknown "super property requires a home object"
    give (.ref (.superProp home (← getNonProxyObj home).proto env.this key))
  | .propsRest env a ps => do
    r.unit?
    pure (.props env a ps, [])
  | .propKey env a p => do
    let key ← toKey (← r.val?)
    match p with
    | .init _ v => pure (.expr env v, [.propValue a key])
    | .method _ f =>
      createData a key (← makeClassMethod env a key "" f)
      give .unit
    | .getter _ f =>
      defineOwn a key
          { get := some (← makeClassMethod env a key "get " f), enumerable := some true,
            configurable := some true }
      give .unit
    | .setter _ f =>
      defineOwn a key
          { set := some (← makeClassMethod env a key "set " f), enumerable := some true,
            configurable := some true }
      give .unit
    | _ => mismatch
  | .propValue a key => do
    createData a key (← r.val?)
    give .unit
  | .propSpread a excluded => do
    copySpread h.call a excluded (← r.val?)
    give .unit
  | .propProto a => do
    match ← r.val? with
    | .obj parent =>
      initializeObj a fun o => { o with proto := some parent }
    | .null =>
      initializeObj a fun o => { o with proto := none }
    | .host name =>
      unknown s!"host value {name} is inspected"
    | _ =>
      pure ()
    give .unit
  | .memberKey env proto c m ms => do
    let home (static : Bool) : Addr := if static then c else proto
    let key ← toKey (← r.val?)
    let field ←
      match m with
      | .method static _ f => do
        defineOwn (home static) key
            { value := some (← makeClassMethod env (home static) key "" f), writable := some true,
              enumerable := some false, configurable := some true }
        pure none
      | .getter static _ f => do
        defineOwn (home static) key
            { get := some (← makeClassMethod env (home static) key "get " f),
              enumerable := some false, configurable := some true }
        pure none
      | .setter static _ f => do
        defineOwn (home static) key
            { set := some (← makeClassMethod env (home static) key "set " f),
              enumerable := some false, configurable := some true }
        pure none
      | .field static _ _ => pure (some (static, key))
      | .staticBlock _ => mismatch
    pure (.members env proto c ms, [.membersCons field])
  | .membersCons field => do give (.keys (field.toList ++ (← r.keys?)))
  | .fieldValue env a key init rest => do
    let v ← r.val?
    unless init.installsPrivate do
      createData a key v
    pure (.fields env a rest, [])
  | .bindPropKey env kind field rest value => do
    let v ← getProp h.call value (← r.val?)
    pure (.bind env kind field v, [.bindPropsRest env kind rest value])
  | .bindPropsRest env kind rest value => do
    r.unit?
    pure (.bindProps env kind rest value, [])
  | .bindElemGuard env kind elements cursor rest => do
    r.unit?
    pure (.bindElems env kind elements cursor rest, [])
  | .bindDefault env kind target => do pure (.bind env kind target (← r.val?), [])
  | .exprStmt => do
    let _ ← r.val?
    give (.flow .normal)
  | .declStmt env kind x => do
    let v ← r.val?
    if kind == .var then writeVar env x v else initVar env x v
    give (.flow .normal)
  | .bindStmt env kind pattern => do pure (.bind env kind pattern (← r.val?), [.unitNormal])
  | .unitNormal => do
    r.unit?
    give (.flow .normal)
  | .retStmt => do give (.flow (.ret (← r.val?)))
  | .iteTest env t e => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then pure (.stmt env t, []) else pure (.stmt env e, [])
  | .loopInit env init test update body postTest => do
    let _ ← r.flow?
    let fresh := (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none
    pure (.loop (← copyBindings env fresh) fresh test update body postTest, [])
  | .loopTest env fresh test update body postTest => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then
      pure (.stmt env body, [.loopBody env fresh test update body postTest])
    else
      give (.flow .normal)
  | .loopBody env fresh test update body postTest => do
    match ← r.flow? with
    | .brk => give (.flow .normal)
    | .ret v => give (.flow (.ret v))
    | .breakTo target => give (.flow (.breakTo target))
    | .continueTo target => give (.flow (.continueTo target))
    | _ =>
      if postTest then
        pure (.expr env test, [.loopPostTest env fresh test update body postTest])
      else
        loopAdvance env fresh test update body postTest
  | .loopPostTest env fresh test update body postTest => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then
      loopAdvance env fresh test update body postTest
    else
      give (.flow .normal)
  | .loopUpdate env fresh test update body postTest => do
    let _ ← r.val?
    pure (.loop env fresh test update body postTest, [])
  | .breakScope => do
    match ← r.flow? with
    | .brk => give (.flow .normal)
    | flow => give (.flow flow)
  | .forOfSource env kind pattern body => do
    let cursor ← getIterator h.call (← r.val?)
    pure (.forOfNext env kind pattern body cursor, [])
  | .forOfBound env body => do
    r.unit?
    pure (.stmt env body, [])
  | .forOfTurn env kind pattern body next => do
    match ← r.flow? with
    | .normal | .cont => pure (.forOfNext env kind pattern body next, [])
    | .brk => do give (.flow (← iteratorClose h.call next (.ok .normal)))
    | .ret v => do give (.flow (← iteratorClose h.call next (.ok (.ret v))))
    | .breakTo label => do give (.flow (← iteratorClose h.call next (.ok (.breakTo label))))
    | .continueTo label => do give (.flow (← iteratorClose h.call next (.ok (.continueTo label))))
  | .labelScope label => do
    match ← r.flow? with
    | .breakTo target => give (.flow (if label == target then .normal else .breakTo target))
    | flow => give (.flow flow)
  | .labelContinue label => do
    match ← r.flow? with
    | .continueTo target => give (.flow (if label == target then .cont else .continueTo target))
    | flow => give (.flow flow)
  | .throwStmt => do throwVal (← r.val?)
  | .catch _ _ _ => do give (.flow (← r.flow?))
  | .finally env finalizer => do pure (.stmt env finalizer, [.afterFinally (.ok (← r.flow?))])
  | .afterFinally body => do
    match ← r.flow? with
    | .normal =>
      match body with
      | .ok flow => give (.flow flow)
      | .error reason => throwVal reason
    | jump => give (.flow jump)
  | .stmtsRest env ss => do
    match ← r.flow? with
    | .normal => pure (.stmts env ss, [])
    | jump => give (.flow jump)

/-- A throw `v` reaches the frame `f`. Only the frames that catch do anything; the others are dropped. -/
def unwind (h : Hooks W) (v : Val) : Frame → M W Next
  | .catch env param handler => do
    let env ←
      match param with
      | some x => declare env [(x, { value := some v, mutable := true })]
      | none => pure env
    pure (.stmt env handler, [])
  | .finally env finalizer => pure (.stmt env finalizer, [.afterFinally (.error v)])
  | .bindElemGuard _ _ _ none _ => throwVal v
  | .bindElemGuard env kind _ (some cursor) rest => do
    let next ← (iteratorClose h.call cursor (.error v) : M W (Option IteratorCursor))
    pure (.bindRest env kind next rest, [])
  | .forOfTurn _ _ _ _ next => do give (.flow (← iteratorClose h.call next (.error v)))
  | _ => pure (.raise v, [])

/-- One step. A throw of the step's runtime operations becomes the control, over the frames below the step. -/
def step (h : Hooks W) : Config → M W Config
  | (.ret r, f :: k) => Next.over k <$> guarded (resume h r f)
  | (.raise v, f :: k) => Next.over k <$> guarded (unwind h v f)
  | (c, k) => Next.over k <$> guarded (enter h c)

/-- Ends with the result of a finished machine, or the throw that left it. -/
def Config.finished? : Config → Option (M W Ret)
  | (.ret r, []) => some (pure r)
  | (.raise v, []) => some (throwVal v)
  | _ => none

/-- Where an activation pauses on a machine that suspends, with the frames that wait for the value it resumes with:
an `await` expression (`Prim.awaitValue`) whose operand is evaluated, or an `await` statement (`Prim.await`), whose
target those frames write. The statement reads the operand from the constant that the statement before it set. -/
def Config.pause? : Config → Option (M W Val × List Frame)
  | (.ret (.vals [v]), .primArgs .awaitValue :: k) => some (pure v, k)
  | (.stmt env (.expr (.prim (.await target) [.var x])), k) =>
    let frames : List Frame :=
      match target with
      | .discard => [.exprStmt]
      | .assign y => [.assignPut env (.name y), .exprStmt]
      | .declare kind y => [.declStmt env kind y]
    some (readVar env x, frames ++ k)
  | _ => none

/-- The shared fragment returns fuel before the two execution modes could
diverge. A completed run therefore witnesses both semantics. -/
inductive Mode where
  | execute (suspends : Bool)
  | shared

instance : Coe Bool Mode := ⟨Mode.execute⟩

/-- Where the machine stops: when it finished, and on a machine that `suspends`, also where it pauses. -/
def Config.stop? (suspends : Mode) (c : Config) : Option (M W Ret) :=
  match c.finished? with
  | some r => some r
  | none =>
    match suspends, c.pause? with
    | .shared, some _ => some outOfFuel
    | .execute true, some (read, k) => some ((fun v => Ret.paused v k) <$> read)
    | _, _ => none

@[simp] theorem Config.stop?_false (c : Config) : c.stop? (W := W) false = c.finished? := by
  unfold Config.stop?
  cases c.finished? <;> rfl

/-- The await handler of a paused activation (`Code.awaitContinuation`) that `callee` is, if it is one. -/
def continuation? (callee : Val) : M W (Option (List Frame × Addr × Bool)) := do
  match callee with
  | .obj a =>
    match ((← getState).objAt a).bind (·.code) with
    | some (.awaitContinuation k promise rejected) => pure (some (k, promise, rejected))
    | _ => pure none
  | _ => pure none

/-- Run an activation of an async function, whose promise is `promise`, from `c` on a machine that suspends
(`run`). Its completion settles the promise, as `AsyncPrefix.invokeBody`. A pause at an `await` (Await,
ECMA-262 § 27.7.5.3) gives the awaited promise two handlers that resume the paused frames. -/
def asyncActivation (call : Call W) (run : Config → M W Ret) (promise : Addr) (c : Config) : M W Val := do
  match ← attempt (run c) with
  | .ok (.flow f) => AsyncPrefix.complete call promise (.ok (← f.functionResult))
  | .ok (.paused v k) =>
    let handler (rejected : Bool) : Obj :=
      { proto := some functionProto, props := [], code := some (.awaitContinuation k promise rejected) }
    -- A throwing constructor getter resumes the catch frames immediately,
    -- before Await can install reactions or suspend the activation.
    match ← attempt (awaitedPromise call v) with
    | .error reason => call (.obj (← alloc (handler true))) .undef [reason]
    | .ok awaited =>
      let onFulfilled ← alloc (handler false)
      let onRejected ← alloc (handler true)
      performPromiseThen awaited
        { capability := none, onFulfilled := some (.obj onFulfilled), onRejected := some (.obj onRejected) }
      pure (.obj promise)
  | .ok _ => mismatch
  | .error reason => AsyncPrefix.complete call promise (.error reason)

/-- `runLocalCall` on a machine that suspends (`run`): an async body is an activation that can pause anywhere. -/
def suspendingLocalCall (call : Call W) (run : Config → M W Ret) (f : Func) (closed : Env) (this : Val) (args : List Val) :
    M W Val :=
  if f.kind.isAsync then do
    let promise ← AsyncPrefix.allocate promiseProto
    match ← attempt (enterFunction f closed this args) with
    | .ok env => asyncActivation call run promise (.stmts env f.body, [])
    | .error reason => AsyncPrefix.complete call promise (.error reason)
  else
    ordinaryCallBody (m := M W) (fun run => run) (fun env ss => run (.stmts env ss, []) >>= Ret.flow?) f closed this
      args

/-- The two machines can enter the same async body when the prefix evaluator
doesn't split it. Require an actual completion: a nested await is stopped by
the shared runner, never converted into an ordinary function return. -/
def sharedLocalCall (call : Call W) (run : Config → M W Ret) (f : Func) (closed : Env) (this : Val) (args : List Val) :
    M W Val :=
  if f.kind.isAsync then
    match splitAwait f.body with
    | some _ => outOfFuel
    | none => AsyncPrefix.invokeBody call promiseProto fun _ => do
      let env ← enterFunction f closed this args
      let .flow flow ← run (.stmts env f.body, []) | outOfFuel
      pure (some (← flow.functionResult))
  else
    ordinaryCallBody (m := M W) (fun run => run) (fun env ss => run (.stmts env ss, []) >>= Ret.flow?) f closed this
      args

/-- `dispatchCall` on the machine, given its run and conversation at the smaller bound. On a machine that `suspends`,
an async body can pause, and an await handler resumes its paused activation. -/
def dispatch (suspends : Mode) (call : Call W) (run : Config → M W Ret) (converse : Nat → List (Option Addr) → Told → M W Val)
    (callee this : Val) (args : List Val) : M W Val :=
  match suspends with
  | .execute false =>
    dispatchCall (fun run => run) (runLocalCall call fun env ss => run (.stmts env ss, []) >>= Ret.flow?) converse callee
      this args
  | .shared => do
    match ← continuation? callee with
    | some _ => outOfFuel
    | none => dispatchCall (fun run => run) (sharedLocalCall call run) converse callee this args
  | .execute true => do
    match ← continuation? callee with
    | some (k, promise, rejected) =>
      let value := args.headD .undef
      asyncActivation call run promise (if rejected then .raise value else .ret (.val value), k)
    | none => dispatchCall (fun run => run) (suspendingLocalCall call run) converse callee this args

mutual
/-- `callFn` on the machine. -/
def call (suspends : Mode) : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, .host IntrinsicName.reflectSet, _, args =>
    reflectedSetWith (fun run => run) (call suspends n) args
  | n + 1, .host IntrinsicName.reflectGet, _, args =>
    reflectedGetWith (fun run => run) (call suspends n) args
  | n + 1, .host Object.definePropertyHandle, _, args =>
    prim (call suspends n) .defineProperty args
  | n + 1, .host IntrinsicName.reflectDefineProperty, _, args =>
    prim (call suspends n) .reflectDefineProperty args
  | n + 1, .host IntrinsicName.objectGetOwnPropertyDescriptor, _, args =>
    prim (call suspends n) .getOwnPropertyDescriptor args
  | n + 1, .host Object.definePropertiesHandle, _, args =>
    prim (call suspends n) .defineProperties args
  | n + 1, .host name, this, args =>
    withArgumentsTag (call suspends n) (.host name) this <|
      withKeyReflection (call suspends n) (.host name) (args.headD .undef)
        (dispatch suspends (call suspends n) (run suspends n) (converse suspends n) (.host name) this args)
  | n + 1, callee, this, args => dispatch suspends (call suspends n) (run suspends n) (converse suspends n) callee this args
/-- `constructTarget` on the machine. -/
def construct (suspends : Mode) : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, newTarget, callee, args =>
    let body (env : Env) (ss : List Stmt) : M W Flow := run suspends n (.stmts env ss, []) >>= Ret.flow?
    let fields (env : Env) (a : Addr) (fs : List (PropertyKey × Expr)) : M W Unit :=
      run suspends n (.fields env a fs, []) >>= Ret.unit?
    match callee with
    | .obj a => do
      match (← getNonProxyObj a).code with
      | some .derived =>
        constructParent (construct suspends n newTarget) (← getNonProxyObj a).proto args
      | some (.derivedFields closed fs) =>
        do
          let receiver ← constructParent (construct suspends n newTarget) (← getNonProxyObj a).proto args
          initDerivedFields fields closed receiver fs
          pure receiver
      | some (.derivedBody before superArgs f closed fs) =>
        do
          let captured := capturesDerivedReceiver before superArgs
          let env ←
            enterFunction (derivedScope before superArgs f captured) closed .undef args newTarget
          match ← body env before with
          | .normal =>
            do
              let parent := (← getNonProxyObj a).proto
              let argv ←
                evalSuperArguments (fun es => run suspends n (.args env es, []) >>= Ret.vals?) env args superArgs
              if (← getNonProxyObj a).proto != parent then
                unknown "superclass changed while evaluating super arguments"
              else
                do
                  let receiver ← constructParent (construct suspends n newTarget) parent argv
                  initCapturedReceiver env receiver captured
                  initDerivedFields fields closed receiver fs
                  match ← body { env with this := receiver } f.body with
                  | .ret (.obj r) =>
                    pure (.obj r)
                  | .ret (.error k msg) =>
                    pure (.error k msg)
                  | .ret (.host name) =>
                    unknown s!"host value {name} is inspected"
                  | .ret .undef | .normal =>
                    pure receiver
                  | .ret _ =>
                    throwErr .type "derived constructor returned a non-object"
                  | _ =>
                    unknown "invalid derived constructor control flow"
          | _ =>
            unknown "invalid derived constructor control flow before super"
      | some (.closure f closed fs) =>
        if f.kind != .normal && f.kind != .classCtor then
          throwErr .type "not a constructor"
        else
          do
            let proto ← getProp (call suspends n) newTarget (.str "prototype")
            let this ← constructorReceiver proto
            fields { closed with this := .obj this } this fs
            let result ←
              match f.opaqueBody with
              | some (_, _, _, .refused reason) =>
                unknown s!"deferred function {f.name}: {reason}"
              | some (_, _, _, .suspended) =>
                unknown "model: a generator is not a constructor"
              | some (code, part, free, .world) =>
                converse suspends n code (free.map (closed.vars.lookup ·))
                    (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
              | none =>
                let env ← enterFunction f closed (.obj this) args newTarget
                match ← body env f.body with
                | .ret value =>
                  pure value
                | _ =>
                  pure .undef
            baseConstructorResult (.obj this) result
      | some (.opaque _ _ _ false) =>
        throwErr .type "not a constructor"
      | some (.opaque code part cells true) =>
        do
          let proto ← getProp (call suspends n) newTarget (.str "prototype")
          let this ← constructorReceiver proto
          let result ←
            converse suspends n code cells
              (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
          baseConstructorResult (.obj this) result
      | some (.host name) =>
        if name == IntrinsicName.object && newTarget == .obj a then constructDirectObject a args
        else if name == CollectionKind.map.identity || name == CollectionKind.set.identity then
          constructCollectionParent (call suspends n) name newTarget args
        else hostNew (converse suspends n) name newTarget args
      | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
        throwErr .type "not a constructor"
    | .host name => constructHost (hostNew (converse suspends n) name newTarget args) name newTarget args
    | _ => throwErr .type "not a constructor"
/-- `converse` on the machine. -/
def converse (suspends : Mode) : Nat → Nat → List (Option Addr) → Told → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, code, cells, told =>
    conversationStep (fun run => run) attempt
      (perform (call suspends n) (fun callee args => construct suspends n callee callee args) code cells)
      (converse suspends n code cells) told
/-- Run the machine from `c` for at most `n` steps. -/
def run (suspends : Mode) : Nat → Config → M W Ret
  | 0, _ => outOfFuel
  | n + 1, c =>
    match c.stop? suspends with
    | some r => r
    | none => do
      let hooks : Hooks W :=
        { call := call suspends n, construct := construct suspends n, converse := converse suspends n,
          expr := fun env e => run suspends n (.expr env e, []) >>= Ret.val?, fuel := n }
      run suspends n (← step hooks c)
end

/-- A statement on a machine of its own. -/
def execStmt (suspends : Mode) (fuel : Nat) (env : Env) (s : Stmt) : M W Flow :=
  run suspends fuel (.stmt env s, []) >>= Ret.flow?

/-- `runUnits` on the machine. -/
def runUnits (suspends : Mode) (fuel : Nat) : List LinkedUnit → M W Unit
  | [] => pure ()
  | (id, s, env) :: rest => do
    let _ ← inRegion id (execStmt suspends fuel env s)
    runUnits suspends fuel rest

/-- A reaction can enqueue jobs twice, in the handler and in the resolving
function. Keep the state between those calls. A capability-free reaction
does not call a resolver, even when the handler returns `undefined`. -/
structure ReactionResult (W : World) where
  completion : Except Val Val
  returned : State W
  resolverResult : Option Val

/-- [NewPromiseReactionJob](https://tc39.es/ecma262/#sec-newpromisereactionjob)
on the suspending machine. Catch only a throw from the handler. A throw
from a resolving function escapes the job. -/
def executeJob (fuel : Nat) : Job → M W (ReactionResult W)
  | .reaction kind capability handler argument => do
    let result ← attempt
      (match handler, kind with
        | some h, _ => call true fuel h .undef [argument]
        | none, .fulfill => pure argument
        | none, .reject => throwVal argument)
    let returned ← getState
    let resolverResult ← match capability, result with
      | none, .ok _ => pure none
      | none, .error _ => unknown "model: a reaction job without a capability threw"
      | some c, .ok v => some <$> call true fuel c.resolve .undef [v]
      | some c, .error e => some <$> call true fuel c.reject .undef [e]
    pure ⟨result, returned, resolverResult⟩
  | .resolveThenable promise thenable then_ => do
    -- The same native registry that created the capability creates a fresh
    -- pair and calls the saved method on its original receiver.
    let .obj _ := thenable | unknown "invalid thenable job receiver"
    let result ← call true fuel (.host Promise.runThenable) (.obj promise) [thenable, then_]
    pure ⟨.ok result, ← getState, none⟩
  | .microtask callback => do
    -- HTML queueMicrotask: invoke with no arguments, report exceptions and
    -- continue the checkpoint. There is no Promise capability to settle.
    let result ← attempt (call true fuel callback .undef [])
    let returned ← getState
    if let .error e := result then
      modifyState fun s => { s with microtaskErrors := s.microtaskErrors.push e }
    pure ⟨result, returned, none⟩

/-- Run a supplied job without dequeuing it. -/
def runJob (fuel : Nat) (job : Job) : M W Unit :=
  executeJob fuel job >>= fun _ => pure ()

/-- Remove exactly the oldest job before dispatch, so both calls enqueue
behind the remaining FIFO. Only an empty queue returns `none`. -/
def stepJob (fuel : Nat) : M W (Option (Job × ReactionResult W)) := fun s =>
  match s.jobs.toList with
  | [] => .ok none s
  | job :: later =>
    ((fun r => some (job, r)) <$> executeJob fuel job) { s with jobs := later.toArray }

/-- Reporting a callback exception does not abort dispatch. Until host error
events are modeled, such a checkpoint cannot certify a normal startup. -/
def finishCheckpoint : M W Unit := fun s =>
  if s.microtaskErrors.isEmpty then .ok () s
  else unknown "uncaught exception in queueMicrotask callback" s

/-- Run queued jobs, oldest first, until none is left: at most `budget` of them. -/
def drainJobs (fuel : Nat) : Nat → M W Unit
  | 0 => fun s => if s.jobs.isEmpty then finishCheckpoint s else .fuel
  | budget + 1 => do
    match ← stepJob fuel with
    | none => finishCheckpoint
    | some _ => drainJobs fuel budget

/-- `runProgram` on the machine: each top-level statement takes at most `fuel` steps. A machine that `suspends`
then runs the queued jobs (at most `fuel` of them), as a host does once module evaluation ends. -/
def runProgram (suspends : Bool) (W : World) (display : Display) (fuel : Nat) (P : Program) : Res W Unit :=
  (do
      let units := unitsOf (← link P)
      match suspends with
      | false => runUnits false fuel units
      | true => do
        runUnits true fuel units
        drainJobs fuel fuel)
    (initialState W P.regions display)

end CoreJS.Machine

end
