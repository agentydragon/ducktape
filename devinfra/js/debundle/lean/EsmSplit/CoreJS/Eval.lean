module

public import EsmSplit.CoreJS.AsyncPrefix
public import EsmSplit.CoreJS.CallDispatch
public import EsmSplit.CoreJS.Iterator
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.CoreJS.Runtime.EvaluatorOps
public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

/-!
# CoreJS: the interpreter

Total functions, by recursion on a bound `fuel` on the depth of the evaluation: every rule spends one unit on each
part it evaluates. A program that needs more ends in `Res.fuel`.

A scope's bindings are made when the scope is entered (a block, a function body; for a module, when the program is linked): `var` names start as
`undefined`, `let`, `const` and class names start uninitialized, and function declarations are made right away. A
declaration statement then only gives its binding a value.
-/

namespace CoreJS

variable {W : World}

/-- Each element takes at most one step. Once the iterator is done, later
elements receive undefined and a binding throw cannot close it. -/
def bindArrayElements (call : Call W) (bindField : BindingPattern → Val → M W Unit) :
    List (Option BindingPattern) → Option IteratorCursor → M W (Option IteratorCursor)
  | [], cursor => pure cursor
  | pattern :: rest, cursor => do
    let result ← cursor.elim (pure none) (fun cursor => iteratorStep call cursor pattern.isSome)
    let value := (result.map Prod.fst).getD .undef
    let next := result.map Prod.snd
    let bound ← attempt (pattern.elim (pure ()) (fun p => bindField p value))
    match bound with
    | .ok _ =>
      bindArrayElements call bindField rest next
    | .error e =>
      match next with
      | none =>
        throwVal e
      | some cursor =>
        iteratorClose call cursor (.error e)

def bindArrayPattern (call : Call W) (fuel : Nat) (bindField : BindingPattern → Val → M W Unit)
    (elements : List (Option BindingPattern)) (rest : Option BindingPattern) (value : Val) :
    M W Unit := do
  let cursor ← getIterator call value
  let next ← bindArrayElements call bindField elements (some cursor)
  match rest with
  | none =>
    match next with
    | none =>
      pure ()
    | some cursor =>
      iteratorClose call cursor (.ok ())
  | some p =>
    let values ← next.elim (pure []) (collectIterator call fuel)
    bindField p (.obj (← alloc (arrayObject values)))

/-- A failed iterator step propagates directly. A break, return, or throw from
the loop body or its binding closes the iterator. -/
def loopIterator (call : Call W) (iteration : Val → M W Flow) : Nat → IteratorCursor → M W Flow
  | 0, _ => outOfFuel
  | n + 1, cursor => do
    let some (value, next) ← iteratorStep call cursor | pure .normal
    match ← attempt (iteration value) with
    | .ok .normal | .ok .cont =>
      loopIterator call iteration n next
    | .ok .brk =>
      iteratorClose call next (.ok .normal)
    | .ok (.ret v) =>
      iteratorClose call next (.ok (.ret v))
    | .ok (.breakTo label) =>
      iteratorClose call next (.ok (.breakTo label))
    | .ok (.continueTo label) =>
      iteratorClose call next (.ok (.continueTo label))
    | .error e =>
      iteratorClose call next (.error e)

/-- Only normal statement completion advances to the remaining statements. -/
abbrev continueBody {m : Type → Type} [Monad m] (first rest : m Flow) : m Flow := do
  match ← first with
  | .normal =>
    rest
  | jump =>
    pure jump

/-- A cleanup sees the effects left by the body, and its own jump wins. -/
abbrev finishFinally {m : Type → Type} [Monad m] (cleanup : m Flow) (throw : Val → m Flow)
    (body : Except Val Flow) : m Flow := do
  match ← cleanup with
  | .normal =>
    match body with
    | .ok flow =>
      pure flow
    | .error reason =>
      throw reason
  | jump =>
    pure jump

/-- Class construction after the inner lexical name has been allocated. -/
@[inline] abbrev buildBaseClass (eval : Env → Expr → M W Val)
    (install : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) : M W Val := do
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
  -- methods and accessors in order; then the class has its name; then the static fields in order
  let keys ← install env proto c members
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


/-- A property step gets the value of the reference and retains its base for EvaluateCall.
A call produces a value with no receiver. After a nullish guard, the next parenthesis
boundary resumes evaluation with the value undefined and no receiver. -/
def evalChain (eval : Expr → M W Val) (args : List Expr → M W (List Val)) (call : Call W) :
    List (ChainStep Expr) → Val → Val → Bool → M W Val
  | [], value, _, _ => pure value
  | .boundary :: tail, value, receiver, _ => evalChain eval args call tail value receiver false
  | _ :: tail, value, receiver, true => evalChain eval args call tail value receiver true
  | .guard :: tail, value, receiver, false => do
    if ← lift (shortCircuits .nullish value W.hostObject) then
      evalChain eval args call tail value receiver false
    else
      evalChain eval args call tail .undef .undef true
  | .get key :: tail, value, _, false => do
    let property ← getProp call value (← eval key)
    evalChain eval args call tail property value false
  | .call argv :: tail, value, receiver, false => do
    let result ← call value receiver (← args argv)
    evalChain eval args call tail result .undef false

mutual
def evalExpr : Nat → Env → Expr → M W Val
  | 0, _, _ => outOfFuel
  | n + 1, env, e =>
    match e with
    | .undef => pure .undef
    | .null => pure .null
    | .bool b => pure (.bool b)
    | .num x => pure (.num x)
    | .str s => pure (.str s)
    | .regexp data => .obj <$> alloc (regexpObject data)
    | .var x => readVar env x
    | .host name => pure (.host name)
    | .this => pure env.this
    | .func f => makeFunc env f
    | .obj props => do
      let a ← alloc { proto := some objectProto, props := [] }
      evalProps n env a props
      pure (.obj a)
    | .arr elems => do
      let vs ← evalArgs n env elems
      let a ← alloc (arrayObject vs)
      pure (.obj a)
    | .spreadArg _ => unknown "spread outside an element or argument list"
    | .cls name self ctor members => do
      let env ← selfScope env self name.spelling
      buildBaseClass (evalExpr n) (evalMembers n) env name self ctor members
    | .derived name self parent members ctor => do
      let env ← selfScope env self name.spelling
      let base ← evalExpr n env parent
      let parents ← classParents (callFn n) base
      finishDerived (evalMembers n) env name self members parents ctor fun c keys =>
          evalStaticInitializers
            (evalExpr n
              { env with
                this := .obj c, home := some c })
            c (staticInitializers members keys)
    | .get o k => readProperty (getProp (callFn n)) (evalExpr n env o) (evalExpr n env k)
    | .getSuper k => do
      getSuperProp (callFn n) env.home env.this (← evalExpr n env k)
    | .chain base steps superReceiver => do
      let value ← evalExpr n env base
      evalChain (evalExpr n env) (evalArgs n env) (callFn n) steps value
        (if superReceiver then env.this else .undef) false
    | .hasProp k o => do
      let key ← evalExpr n env k
      let base ← evalExpr n env o
      hasProp key base
    | .delete o k => do
      let base ← evalExpr n env o
      let key ← evalExpr n env k
      deleteProp base key
    | .assign t rhs => do
      let r ← evalTarget n env t
      let v ← evalExpr n env rhs
      -- A property reference carries its raw key. PutValue checks the base and
      -- converts the key after the RHS has finished.
      putRef (callFn n) env r v
      pure v
    | .assignOp t op rhs => do
      let r ← evalTarget n env t
      let old ← getRef (callFn n) env r
      let v ← applyBinary (callFn n) op old (← evalExpr n env rhs)
      putRef (callFn n) env r v
      pure v
    | .assignLogical t op rhs => do
      let r ← evalTarget n env t
      let old ← getRef (callFn n) env r
      if ← lift (shortCircuits op old W.hostObject) then
        pure old
      else
        let v ← evalExpr n env rhs
        putRef (callFn n) env r v
        pure v
    | .update t inc pre => do
      let r ← evalTarget n env t
      match ← getRef (callFn n) env r with
      | .bigint old =>
        let new := if inc then old + 1 else old - 1
        putRef (callFn n) env r (.bigint new)
        pure (.bigint (if pre then new else old))
      | value =>
        let old ← lift (toNumber value)
        let new := if inc then old + 1.0 else old - 1.0
        putRef (callFn n) env r (.num new)
        pure (.num (if pre then new else old))
    | .call f args => directExprCall (callFn n) (evalExpr n env f) (evalArgs n env args)
    | .callMethod o k args => do
      let base ← evalExpr n env o
      let key ← evalExpr n env k
      let callee ← getProp (callFn n) base key
      callFn n callee base (← evalArgs n env args)
    | .callSuper k args => do
      let callee ← getSuperProp (callFn n) env.home env.this (← evalExpr n env k)
      callFn n callee env.this (← evalArgs n env args)
    | .new f args => do
      let callee ← evalExpr n env f
      constructTarget n callee callee (← evalArgs n env args)
    | .prim p args => do
      prim (callFn n) p (← evalArgs n env args)
    | .unary .typeof (.var x) =>
      -- `typeof` of a name that does not resolve is "undefined"; in the dead zone it throws like any read
      if (env.vars.lookup x).isNone then pure (.str "undefined")
      else do
        let v ← readVar env x
        lift (unop (← getState) .typeof v)
    | .unary op a => do
      let v ← evalExpr n env a
      lift (unop (← getState) op v)
    | .binary op a b => do
      let x ← evalExpr n env a
      applyBinary (callFn n) op x (← evalExpr n env b)
    | .logical op a b => do
      let x ← evalExpr n env a
      if ← lift (shortCircuits op x W.hostObject) then
        pure x
      else
        evalExpr n env b
    | .cond c t e => do
      if ← lift (toBoolean (← evalExpr n env c) W.hostObject) then
        evalExpr n env t
      else
        evalExpr n env e
    | .seq a b => do
      let _ ← evalExpr n env a
      evalExpr n env b
def evalArgs : Nat → Env → List Expr → M W (List Val)
  | 0, _, _ => outOfFuel
  | _ + 1, _, [] => pure []
  | n + 1, env, e :: es => do
    let (spread, operand) := e.argument
    let v ← evalExpr n env operand
    let values ←
      if spread then
        iteratorValues n (callFn n) v
      else
        pure [v]
    return values ++ (← evalArgs n env es)
def evalTarget : Nat → Env → Target → M W Ref
  | 0, _, _ => outOfFuel
  | _ + 1, _, .var x => pure (.name x)
  | _ + 1, _, .frozen x => pure (.frozen x)
  | n + 1, env, .member o k => do
    let base ← evalExpr n env o
    pure (.prop base (← evalExpr n env k))
  | n + 1, env, .superMember k => do
    -- MakeSuperPropertyReference reads the home object's prototype after the key expression
    -- and before the right-hand side. PutValue converts the key.
    let key ← evalExpr n env k
    let some home := env.home | unknown "super property requires a home object"
    pure (.superProp home (← getNonProxyObj home).proto env.this key)
/-- The properties of an object literal, in order, on the new object at `a`. -/
def evalProps : Nat → Env → Addr → List PropDef → M W Unit
  | 0, _, _, _ => outOfFuel
  | _ + 1, _, _, [] => pure ()
  | n + 1, env, a, p :: ps => do
    match p with
    | .init k v =>
      let key ← toKey (← evalExpr n env k)
      createData a key (← evalExpr n env v)
    | .method k f =>
      let key ← toKey (← evalExpr n env k)
      createData a key (← makeClassMethod env a key "" f)
    | .getter k f =>
      let key ← toKey (← evalExpr n env k)
      defineOwn a key
          { get := some (← makeClassMethod env a key "get " f), enumerable := some true,
            configurable := some true }
    | .setter k f =>
      let key ← toKey (← evalExpr n env k)
      defineOwn a key
          { set := some (← makeClassMethod env a key "set " f), enumerable := some true,
            configurable := some true }
    | .spread source excluded =>
      copySpread (callFn n) a excluded (← evalExpr n env source)
    | .proto v =>
      match ← evalExpr n env v with
      | .obj parent =>
        initializeObj a fun o => { o with proto := some parent }
      | .null =>
        initializeObj a fun o => { o with proto := none }
      | .host name =>
        unknown s!"host value {name} is inspected"
      | _ =>
        pure ()
    evalProps n env a ps
/-- The members of a class body: methods and accessors are defined now. Of each field, in order, its key is returned
and whether it is static; its initializer is in the text (`fieldInits`). -/
def evalMembers : Nat → Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey))
  | 0, _, _, _, _ => outOfFuel
  | _ + 1, _, _, _, [] => pure []
  | n + 1, env, proto, c, m :: ms => do
    let home (static : Bool) : Addr := if static then c else proto
    let field ←
      match m with
      | .method static k f =>
        do
          let key ← toKey (← evalExpr n env k)
          defineOwn (home static) key
              { value := some (← makeClassMethod env (home static) key "" f), writable := some true,
                enumerable := some false, configurable := some true }
          pure none
      | .getter static k f =>
        do
          let key ← toKey (← evalExpr n env k)
          defineOwn (home static) key
              { get := some (← makeClassMethod env (home static) key "get " f),
                enumerable := some false, configurable := some true }
          pure none
      | .setter static k f =>
        do
          let key ← toKey (← evalExpr n env k)
          defineOwn (home static) key
              { set := some (← makeClassMethod env (home static) key "set " f),
                enumerable := some false, configurable := some true }
          pure none
      | .field static k _ =>
        do
          pure (some (static, ← toKey (← evalExpr n env k)))
      | .staticBlock _ =>
        pure none
    pure (field.toList ++ (← evalMembers n env proto c ms))
/-- Fields, in order, on the object at `a`: each initializer runs in `env`, whose `this` is that object. -/
def evalFields : Nat → Env → Addr → List (PropertyKey × Expr) → M W Unit
  | 0, _, _, _ => outOfFuel
  | _ + 1, _, _, [] => pure ()
  | n + 1, env, a, (k, init) :: rest => do
    let value ← evalExpr n env init
    unless init.installsPrivate do
      createData a k value
    evalFields n env a rest
def callFn : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, .host IntrinsicName.reflectSet, _, args =>
    reflectedSetWith (fun run => run) (callFn n) args
  | n + 1, .host IntrinsicName.reflectGet, _, args =>
    reflectedGetWith (fun run => run) (callFn n) args
  -- Descriptor operations consume PropertyKeys inside the engine. Keep
  -- symbols intact and let descriptor getters use the smaller call fuel.
  | n + 1, .host Object.definePropertyHandle, _, args =>
    prim (callFn n) .defineProperty args
  | n + 1, .host IntrinsicName.reflectDefineProperty, _, args =>
    prim (callFn n) .reflectDefineProperty args
  | n + 1, .host IntrinsicName.objectGetOwnPropertyDescriptor, _, args =>
    prim (callFn n) .getOwnPropertyDescriptor args
  | n + 1, .host Object.definePropertiesHandle, _, args =>
    prim (callFn n) .defineProperties args
  | n + 1, .host name, this, args =>
    withArgumentsTag (callFn n) (.host name) this <|
      withKeyReflection (callFn n) (.host name) (args.headD .undef)
        (dispatchCall (fun run => run) (runLocalCall (callFn n) (execStmts n)) (converse n) (.host name) this args)
  | n + 1, callee, this, args =>
    dispatchCall (fun run => run) (runLocalCall (callFn n) (execStmts n)) (converse n) callee this args

/-- Default derived constructors preserve the original new target through the superclass chain. -/
def constructTarget : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, newTarget, callee, args =>
    match callee with
    | .obj a => do
      match (← getNonProxyObj a).code with
      | some .derived =>
        constructParent (constructTarget n newTarget) (← getNonProxyObj a).proto args
      | some (.derivedFields closed fields) =>
        do
          let receiver ← constructParent (constructTarget n newTarget) (← getNonProxyObj a).proto args
          initDerivedFields (evalFields n) closed receiver fields
          pure receiver
      | some (.derivedBody before superArgs body closed fields) =>
        do
          let captured := capturesDerivedReceiver before superArgs
          let env ←
            enterFunction (derivedScope before superArgs body captured) closed .undef args newTarget
          match ← execStmts n env before with
          | .normal =>
            do
              let parent := (← getNonProxyObj a).proto
              let argv ← evalSuperArguments (evalArgs n env) env args superArgs
              -- ECMA-262 selects the superclass before evaluating arguments. V8 can select it after.
              if (← getNonProxyObj a).proto != parent then
                unknown "superclass changed while evaluating super arguments"
              else
                do
                  let receiver ← constructParent (constructTarget n newTarget) parent argv
                  initCapturedReceiver env receiver captured
                  initDerivedFields (evalFields n) closed receiver fields
                  match ← execStmts n { env with this := receiver } body.body with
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
      | some (.closure f closed fields) =>
        if f.kind != .normal && f.kind != .classCtor then
          throwErr .type "not a constructor"
        else
          do
            let proto ← getProp (callFn n) newTarget (.str "prototype")
            let this ← constructorReceiver proto
            evalFields n { closed with this := .obj this } this fields
            let result ←
              match f.opaqueBody with
              | some (_, _, _, .refused reason) =>
                unknown s!"deferred function {f.name}: {reason}"
              | some (_, _, _, .suspended) =>
                unknown "model: a generator is not a constructor"
              | some (code, part, free, .world) =>
                converse n code (free.map (closed.vars.lookup ·))
                    (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
              | none =>
                let env ← enterFunction f closed (.obj this) args newTarget
                match ← execStmts n env f.body with
                | .ret value =>
                  pure value
                | _ =>
                  pure .undef
            baseConstructorResult (.obj this) result
      | some (.opaque _ _ _ false) =>
        throwErr .type "not a constructor"
      | some (.opaque code part cells true) =>
        do
          let proto ← getProp (callFn n) newTarget (.str "prototype")
          let this ← constructorReceiver proto
          let result ←
            converse n code cells
              (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
          baseConstructorResult (.obj this) result
      | some (.host name) =>
        if name == IntrinsicName.object && newTarget == .obj a then constructDirectObject a args
        else if name == CollectionKind.map.identity || name == CollectionKind.set.identity then
          constructCollectionParent (callFn n) name newTarget args
        else hostNew (converse n) name newTarget args
      | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
        throwErr .type "not a constructor"
    | .host name => constructHost (hostNew (converse n) name newTarget args) name newTarget args
    | _ => throwErr .type "not a constructor"
def bindPattern : Nat → Env → DeclKind → BindingPattern → Val → M W Unit
  | 0, _, _, _, _ => outOfFuel
  | _ + 1, env, kind, .name x, value =>
    if kind == .var then writeVar env x value else initVar env x value
  | n + 1, env, kind, .object props, value =>
    -- RequireObjectCoercible runs before even the first computed key, including
    -- when the pattern has no properties.
    match value with
    | .undef | .null => throwErr .type "cannot destructure undefined or null"
    | _ =>
      props.forM fun (key, field) => do
        let key ← evalExpr n env key
        let v ← getProp (callFn n) value key
        bindPattern n env kind field v
  | n + 1, env, kind, .array elements rest, value =>
    bindArrayPattern (callFn n) n (bindPattern n env kind) elements rest value
  | n + 1, env, kind, .defaultValue target init, value => do
    let v ←
      if let .undef := value then
        evalExpr n env init
      else
        pure value
    bindPattern n env kind target v
def execStmt : Nat → Env → Stmt → M W Flow
  | 0, _, _ => outOfFuel
  | n + 1, env, s =>
    match s with
    | .expr e => do
      let _ ← evalExpr n env e
      pure .normal
    | .decl .var x e => do
      writeVar env x (← evalExpr n env e)
      pure .normal
    | .decl _ x e => do
      initVar env x (← evalExpr n env e)
      pure .normal
    | .bind kind pattern e => do
      bindPattern n env kind pattern (← evalExpr n env e)
      pure .normal
    | .varDecl _ | .funDecl _ => pure .normal
    | .ret e => .ret <$> evalExpr n env e
    | .ite c t e => do
      if ← lift (toBoolean (← evalExpr n env c) W.hostObject) then
        execStmt n env t
      else
        execStmt n env e
    | .block ss => do
      execStmts n (← enterBlock env ss) ss
    | .loop init test update body postTest => do
      let env ← enterBlock env init
      let _ ← execStmts n env init
      let fresh := (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none
      loop n (← copyBindings env fresh) fresh test update body postTest
    | .breakScope body => do
      match ← execStmt n env body with
      | .brk =>
        pure .normal
      | result =>
        pure result
    | .forOf kind pattern source body => do
      let declarations := [Stmt.bind kind pattern .undef]
      -- Lexical head names already shadow outer names while the iterable is evaluated.
      let sourceEnv ← enterBlock env declarations
      let cursor ← getIterator (callFn n) (← evalExpr n sourceEnv source)
      loopIterator (callFn n)
          (fun value => do
            let iterationEnv ← enterBlock env declarations
            bindPattern n iterationEnv kind pattern value
            execStmt n iterationEnv body)
          n cursor
    | .brk => pure .brk
    | .cont => pure .cont
    | .breakTo label => pure (.breakTo label)
    | .continueTo label => pure (.continueTo label)
    | .labelScope label body => do
      match ← execStmt n env body with
      | .breakTo target => if label == target then pure .normal else pure (.breakTo target)
      | result => pure result
    | .labelContinue label body => do
      match ← execStmt n env body with
      | .continueTo target => if label == target then pure .cont else pure (.continueTo target)
      | result => pure result
    | .throw e => do
      throwVal (← evalExpr n env e)
    | .tryCatch body param handler => fun s =>
      match execStmt n env body s with
      | .throw v s =>
        (do
            let env ←
              match param with
              | some x =>
                declare env [(x, { value := some v, mutable := true })]
              | none =>
                pure env
            execStmt n env handler)
          s
      | r => r
    | .tryFinally body finalizer => fun s =>
      -- the finalizer runs after a normal end, a jump or a throw; if it jumps or throws itself, that wins
      match execStmt n env body s with
      | .ok flow s => finishFinally (execStmt n env finalizer) throwVal (.ok flow) s
      | .throw v s => finishFinally (execStmt n env finalizer) throwVal (.error v) s
      | r => r
    | .opaque code decls funs free .world => do
      let _ ←
        converse n code (opaqueCells env decls funs free)
            (.run code 0 (.prim .undef) (← toW env.this) [] false)
      pure .normal
    | .opaque code decls funs free (.closures fns) => do
      initClosures code (opaqueCells env decls funs free) env decls fns (funs.length + 1)
      pure .normal
def execStmts : Nat → Env → List Stmt → M W Flow
  | 0, _, _ => outOfFuel
  | _ + 1, _, [] => pure .normal
  | n + 1, env, s :: ss => continueBody (execStmt n env s) (execStmts n env ss)
/-- A conversation with the world about the opaque code `code`, which was handed `cells`: each request of the world
is carried out with the smaller bound, until the world ends the code. -/
def converse : Nat → Nat → List (Option Addr) → Told → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, code, cells, told =>
    conversationStep (fun run => run) attempt
      (perform (callFn n) (fun callee args => constructTarget n callee callee args) code cells)
      (converse n code cells) told
/-- Test the condition at its designated phase. At the other phase, proceed
without evaluating it or changing state. -/
def loopCondition (evaluate : Bool) (test : M W Val) : M W Bool :=
  if evaluate then test >>= fun v => lift (toBoolean v W.hostObject) else pure true
/-- A loop turn uses the same sub-fuel for its body and condition. A post-test
loop reaches its test only after a normal body or an unlabeled continue.
`fresh` holds the per-iteration `let` bindings of a `for` loop. -/
def loop : Nat → Env → List Name → Expr → Expr → Stmt → Bool → M W Flow
  | 0, _, _, _, _, _, _ => outOfFuel
  | n + 1, env, fresh, test, update, body, postTest => do
    if !(← loopCondition (!postTest) (evalExpr n env test)) then
      pure .normal
    else
      match ← execStmt n env body with
      | .brk =>
        pure .normal
      | .ret v =>
        pure (.ret v)
      | .breakTo target =>
        pure (.breakTo target)
      | .continueTo target =>
        pure (.continueTo target)
      | _ =>
        do
          if !(← loopCondition postTest (evalExpr n env test)) then
            return .normal
          let env ← copyBindings env fresh
          let _ ← evalExpr n env update
          loop n env fresh test update body postTest
end

/-- A direct call of a non-proxy closure spends one tick on dispatch.
Class constructors reject calls before body selection, and opaque code
can refuse, suspend, or enter a world conversation. Leave receiver binding,
argument setup and async execution to the actual local evaluator. -/
theorem callFn_local {s : State W} {a : Addr} {o : Obj} {f : Func} {closed : Env} {fields}
    (atObj : s.objAt a = some o) (ordinary : o.proxy = none)
    (code : o.code = some (.closure f closed fields))
    (callable : (f.kind == .classCtor) = false) (source : f.opaqueBody = none)
    (n : Nat) (this : Val) (args : List Val) :
    callFn (n + 1) (.obj a) this args s =
      runLocalCall (callFn n) (execStmts n) f closed this args s := by
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, atObj, ordinary]
  simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
    State.proxyOf, pure, M.bind_apply, atObj, Option.bind_some, ordinary, get, code,
    callable, Bool.false_eq_true, ↓reduceIte, source]

/-! ## Stable interfaces for abrupt statement completion -/

/-- `tryCatch` is the evaluator bind of `attempt` and its thrown-value response.
Unknown, fuel, and sealed-write outcomes stay outside that reply. -/
theorem execStmt_tryCatch (n : Nat) (env : Env) (body : Stmt) (param : Option Name)
    (handler : Stmt) :
    execStmt (n + 1) env (.tryCatch body param handler) =
      ((attempt (execStmt n env body) : M W (Except Val Flow)) >>= (fun result =>
        match result with
        | .ok flow => pure flow
        | .error value => do
          let caught ←
            match param with
            | some name => declare env [(name, { value := some value, mutable := true })]
            | none => pure env
          execStmt n caught handler)) := by
  funext state
  cases h : execStmt n env body state <;> simp [execStmt, attempt, h, M.bind_apply]
  all_goals rfl

/-- `tryFinally` uses the same evaluator completion interface as other
abrupt-result handlers: a normal finalizer preserves the body's completion;
a jump or throw from it takes precedence. -/
theorem execStmt_tryFinally (n : Nat) (env : Env) (body finalizer : Stmt) :
    execStmt (n + 1) env (.tryFinally body finalizer) =
      (attempt (execStmt n env body) : M W (Except Val Flow)) >>=
        finishFinally (execStmt n env finalizer) (fun value => (throwVal value : M W Flow)) := by
  funext state
  cases h : execStmt n env body state <;>
    simp [execStmt, attempt, finishFinally, h, M.bind_apply]

/-- A conditional evaluates its test once. Both truthiness and the chosen branch see
the state left by the test. Any abrupt result of the test or branch propagates. -/
theorem evalExpr_cond (n : Nat) (env : Env) (test yes no : Expr) (s : State W) :
    evalExpr (n + 1) env (.cond test yes no) s =
      match evalExpr n env test s with
      | .ok v s' =>
        (do
            let b ← lift (toBoolean v W.hostObject)
            evalExpr n env (if b then yes else no))
          s'
      | .throw v s' => .throw v s'
      | .unknown why s' => .unknown why s'
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  rw [evalExpr]
  cases h : evalExpr n env test s with
  | ok v s' =>
    cases ht : toBoolean v W.hostObject with
    | ok b => cases b <;> simp [bind, h, ht, lift, pure]
    | error err => cases err <;> simp [bind, h, ht, lift, throwErr, throwVal, unknown]
  | _ => simp [bind, h]

/-- A skipped chain executes no keys or arguments up to its enclosing boundary. -/
theorem evalChain_skipped (eval : Expr → M W Val) (args : List Expr → M W (List Val)) (call : Call W)
    (steps : List (ChainStep Expr)) (unbroken : .boundary ∉ steps) :
    evalChain eval args call steps .undef .undef true = pure .undef := by
  induction steps with
  | nil => rfl
  | cons step tail ih =>
    cases step <;> simp_all [evalChain]

theorem evalExpr_chain_skip (n : Nat) (env : Env) (o : Expr) (tail : List (ChainStep Expr))
    {s post : State W} {base : Val} (receiver : evalExpr n env o s = .ok base post)
    (skips : shortCircuits .nullish base W.hostObject = .ok false) (unbroken : .boundary ∉ tail) :
    evalExpr (n + 1) env (.chain o (.guard :: tail)) s = .ok .undef post := by
  simp [evalExpr, evalChain, bind, pure, receiver, skips, lift, evalChain_skipped _ _ _ tail unbroken]

/-- A throwing getter retains its state and suppresses every continuation, including
those outside the guarded region. -/
theorem evalExpr_chain_get_throw (n : Nat) (env : Env) (o k : Expr) (tail : List (ChainStep Expr))
    {s ready keyed stopped : State W} {base key why : Val}
    (receiver : evalExpr n env o s = .ok base ready)
    (continues : shortCircuits .nullish base W.hostObject = .ok true)
    (evalKey : evalExpr n env k ready = .ok key keyed)
    (getter : getProp (callFn n) base key keyed = .throw why stopped) :
    evalExpr (n + 1) env (.chain o (.guard :: .get k :: tail)) s = .throw why stopped := by
  simp [evalExpr, evalChain, bind, pure, receiver, continues, lift, evalKey, getter]

def construct (n : Nat) (callee : Val) (args : List Val) : M W Val :=
  constructTarget n callee callee args

/-! ## Explicit global environment

These operations are deliberately independent of lowering and host profiles. A caller supplies a
complete ordinary global object and a declarative record; an exotic or partially known global object
cannot be represented by silently leaving properties out. -/

/-- Name resolution yields a reference, before evaluating an assignment's right-hand side. -/
inductive GlobalReference where
  | declarative (cell : Addr)
  | object (object : Addr)
  | unresolvable

/-- Lexical bindings passed in `env` shadow the global declarative and object records. -/
def resolveGlobal (env : Env) (global : GlobalEnv) (name : Name) : M W GlobalReference := do
  match env.vars.lookup name <|> global.declarative.lookup name with
  | some a =>
    pure (.declarative a)
  | none =>
    let _ ← getNonProxyObj global.object
    if (← lookupProp global.object (.str name)).isSome then
      pure (.object global.object)
    else
      pure .unresolvable

/-- Read a resolved reference. A deleted object binding becomes unresolvable. -/
def readGlobal (call : Call W) (name : Name) : GlobalReference → M W Val
  | .declarative a => readVar ⟨[(name, a)], .undef, none⟩ name
  | .object a => do
    if (← lookupProp a (.str name)).isNone then
      throwErr .reference s!"{name} is not defined"
    else
      getFrom call a (.obj a) (.str name)
  | .unresolvable => throwErr .reference s!"{name} is not defined"

/-- `typeof` suppresses only an unresolvable reference, not a TDZ or getter failure. -/
def typeofGlobal (call : Call W) (name : Name) (ref : GlobalReference) : M W Val := do
  match ref with
  | .unresolvable =>
    pure (.str "undefined")
  | _ =>
    let value ← readGlobal call name ref
    pure (.str (← lift (typeOf (← getState) value)))

/-- Strict assignment checks the binding again after evaluating the right-hand side. -/
def writeGlobal (call : Call W) (name : Name) (ref : GlobalReference) (v : Val) : M W Unit := do
  match ref with
  | .declarative a =>
    writeVar ⟨[(name, a)], .undef, none⟩ name v
  | .object a =>
    if (← lookupProp a (.str name)).isNone then
      throwErr .reference s!"{name} is not defined"
    else
      setProp call (.obj a) (.str name) v
  | .unresolvable =>
    throwErr .reference s!"{name} is not defined"

/-- Non-strict deletion of an environment binding; strict unqualified deletion is a syntax error. -/
def deleteGlobal (name : Name) : GlobalReference → M W Bool
  | .unresolvable => pure true
  | .declarative _ => pure false
  | .object a => do
    match (← getNonProxyObj a).props.lookup (.str name) with
    | none =>
      pure true
    | some p =>
      if p.configurable then
        writeObj a fun o => { o with props := o.props.filter (·.1 != .str name) }
        pure true
      else
        pure false

/-- Run a top-level statement in its region. -/
def runUnit (fuel : Nat) (env : Env) (id : Nat) (s : Stmt) : M W Flow :=
  inRegion id (execStmt fuel env s)

/-- Run the statements in order, each in the scope of its module. Each has `fuel` for itself. -/
def runUnits (fuel : Nat) : List LinkedUnit → M W Unit
  | [] => pure ()
  | (id, s, env) :: rest => do
    let _ ← runUnit fuel env id s
    runUnits fuel rest

/-- Run `P` in world `W` under presentation `display`. -/
def runProgram (W : World) (display : Display) (fuel : Nat) (P : Program) : Res W Unit :=
  (do
      runUnits fuel (unitsOf (← link P)))
    (initialState W P.regions display)

end CoreJS

end
