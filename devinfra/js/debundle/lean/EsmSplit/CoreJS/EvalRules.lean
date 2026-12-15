module

public import EsmSplit.CoreJS.Eval

@[expose] public section

/-!
# CoreJS: the evaluator's rules over any semantics of the parts

`Rule.expr S` and the other `Rule` functions are the rules of `Eval.lean`'s evaluator with the parts (the
evaluator's own functions at the smaller bound) taken from `S`. The evaluator with the bound `n + 1` is the rules
over the evaluator with the bound `n` (`evalExpr_succ`, …). The frame-stack machine satisfies the same rules
(`MachineAdequacy.lean`), which is how the two are compared.
-/

namespace CoreJS

variable {W : World}

/-- What the evaluator's rules need of the parts they evaluate. -/
structure Sem (W : World) where
  expr : Env → Expr → M W Val
  args : Env → List Expr → M W (List Val)
  target : Env → Target → M W Ref
  props : Env → Addr → List PropDef → M W Unit
  members : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey))
  fields : Env → Addr → List (PropertyKey × Expr) → M W Unit
  call : Call W
  construct : Val → Val → List Val → M W Val
  binding : Env → DeclKind → BindingPattern → Val → M W Unit
  stmt : Env → Stmt → M W Flow
  stmts : Env → List Stmt → M W Flow
  loop : Env → List Name → Expr → Expr → Stmt → Bool → M W Flow
  converse : Nat → List (Option Addr) → Told → M W Val
  /-- The bound of the runtime loops that the evaluator bounds by its own (iterator draining, `for … of`). -/
  fuel : Nat

/-- `m`, with a throw handed to `handler` (the evaluator's `try … catch`). -/
def catchThrow {α : Type} (m : M W α) (handler : Val → M W α) : M W α := fun s =>
  match m s with
  | .throw v s => handler v s
  | r => r

/-- `m`, with a normal end, a jump or a throw handed to `finish` (the evaluator's `try … finally`). -/
def thenFinally (m : M W Flow) (finish : Except Val Flow → M W Flow) : M W Flow := fun s =>
  match m s with
  | .ok flow s => finish (.ok flow) s
  | .throw v s => finish (.error v) s
  | r => r

/-- The evaluator with the bound `n`. -/
def Sem.at (n : Nat) : Sem W where
  expr := evalExpr n
  args := evalArgs n
  target := evalTarget n
  props := evalProps n
  members := evalMembers n
  fields := evalFields n
  call := callFn n
  construct := constructTarget n
  binding := bindPattern n
  stmt := execStmt n
  stmts := execStmts n
  loop := CoreJS.loop n
  converse := CoreJS.converse n
  fuel := n

def Rule.expr (S : Sem W) : Env → Expr → M W Val
  | env, e =>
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
      S.props env a props
      pure (.obj a)
    | .arr elems => do
      let vs ← S.args env elems
      let a ← alloc (arrayObject vs)
      pure (.obj a)
    | .spreadArg _ => unknown "spread outside an element or argument list"
    | .cls name self ctor members => do
      let env ← selfScope env self name.spelling
      buildBaseClass (S.expr) (S.members) env name self ctor members
    | .derived name self parent members ctor => do
      let env ← selfScope env self name.spelling
      let base ← S.expr env parent
      let parents ← classParents (S.call) base
      finishDerived (S.members) env name self members parents ctor fun c keys =>
          evalStaticInitializers
            (S.expr
              { env with
                this := .obj c, home := some c })
            c (staticInitializers members keys)
    | .get o k => readProperty (getProp (S.call)) (S.expr env o) (S.expr env k)
    | .getSuper k => do
      getSuperProp (S.call) env.home env.this (← S.expr env k)
    | .chain base steps superReceiver => do
      let value ← S.expr env base
      evalChain (S.expr env) (S.args env) (S.call) steps value
        (if superReceiver then env.this else .undef) false
    | .hasProp k o => do
      let key ← S.expr env k
      let base ← S.expr env o
      hasProp key base
    | .delete o k => do
      let base ← S.expr env o
      let key ← S.expr env k
      deleteProp base key
    | .assign t rhs => do
      let r ← S.target env t
      let v ← S.expr env rhs
      -- A property reference carries its raw key. PutValue checks the base and
      -- converts the key after the RHS has finished.
      putRef (S.call) env r v
      pure v
    | .assignOp t op rhs => do
      let r ← S.target env t
      let old ← getRef (S.call) env r
      let v ← applyBinary S.call op old (← S.expr env rhs)
      putRef (S.call) env r v
      pure v
    | .assignLogical t op rhs => do
      let r ← S.target env t
      let old ← getRef (S.call) env r
      if ← lift (shortCircuits op old W.hostObject) then
        pure old
      else
        let v ← S.expr env rhs
        putRef (S.call) env r v
        pure v
    | .update t inc pre => do
      let r ← S.target env t
      match ← getRef (S.call) env r with
      | .bigint old =>
        let new := if inc then old + 1 else old - 1
        putRef (S.call) env r (.bigint new)
        pure (.bigint (if pre then new else old))
      | value =>
        let old ← lift (toNumber value)
        let new := if inc then old + 1.0 else old - 1.0
        putRef (S.call) env r (.num new)
        pure (.num (if pre then new else old))
    | .call f args => directExprCall (S.call) (S.expr env f) (S.args env args)
    | .callMethod o k args => do
      let base ← S.expr env o
      let key ← S.expr env k
      let callee ← getProp (S.call) base key
      S.call callee base (← S.args env args)
    | .callSuper k args => do
      let callee ← getSuperProp (S.call) env.home env.this (← S.expr env k)
      S.call callee env.this (← S.args env args)
    | .new f args => do
      let callee ← S.expr env f
      S.construct callee callee (← S.args env args)
    | .prim p args => do
      prim (S.call) p (← S.args env args)
    | .unary .typeof (.var x) =>
      -- `typeof` of a name that does not resolve is "undefined"; in the dead zone it throws like any read
      if (env.vars.lookup x).isNone then pure (.str "undefined")
      else do
        let v ← readVar env x
        lift (unop (← getState) .typeof v)
    | .unary op a => do
      let v ← S.expr env a
      lift (unop (← getState) op v)
    | .binary op a b => do
      let x ← S.expr env a
      applyBinary S.call op x (← S.expr env b)
    | .logical op a b => do
      let x ← S.expr env a
      if ← lift (shortCircuits op x W.hostObject) then
        pure x
      else
        S.expr env b
    | .cond c t e => do
      if ← lift (toBoolean (← S.expr env c) W.hostObject) then
        S.expr env t
      else
        S.expr env e
    | .seq a b => do
      let _ ← S.expr env a
      S.expr env b

def Rule.args (S : Sem W) : Env → List Expr → M W (List Val)
  | _, [] => pure []
  | env, e :: es => do
    let (spread, operand) := e.argument
    let v ← S.expr env operand
    let values ←
      if spread then
        iteratorValues S.fuel (S.call) v
      else
        pure [v]
    return values ++ (← S.args env es)

def Rule.target (S : Sem W) : Env → Target → M W Ref
  | _, .var x => pure (.name x)
  | _, .frozen x => pure (.frozen x)
  | env, .member o k => do
    let base ← S.expr env o
    pure (.prop base (← S.expr env k))
  | env, .superMember k => do
    -- MakeSuperPropertyReference reads the home object's prototype after the key expression
    -- and before the right-hand side. PutValue converts the key.
    let key ← S.expr env k
    let some home := env.home | unknown "super property requires a home object"
    pure (.superProp home (← getNonProxyObj home).proto env.this key)

def Rule.props (S : Sem W) : Env → Addr → List PropDef → M W Unit
  | _, _, [] => pure ()
  | env, a, p :: ps => do
    match p with
    | .init k v =>
      let key ← toKey (← S.expr env k)
      createData a key (← S.expr env v)
    | .method k f =>
      let key ← toKey (← S.expr env k)
      createData a key (← makeClassMethod env a key "" f)
    | .getter k f =>
      let key ← toKey (← S.expr env k)
      defineOwn a key
          { get := some (← makeClassMethod env a key "get " f), enumerable := some true,
            configurable := some true }
    | .setter k f =>
      let key ← toKey (← S.expr env k)
      defineOwn a key
          { set := some (← makeClassMethod env a key "set " f), enumerable := some true,
            configurable := some true }
    | .spread source excluded =>
      copySpread (S.call) a excluded (← S.expr env source)
    | .proto v =>
      match ← S.expr env v with
      | .obj parent =>
        initializeObj a fun o => { o with proto := some parent }
      | .null =>
        initializeObj a fun o => { o with proto := none }
      | .host name =>
        unknown s!"host value {name} is inspected"
      | _ =>
        pure ()
    S.props env a ps

def Rule.members (S : Sem W) : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey))
  | _, _, _, [] => pure []
  | env, proto, c, m :: ms => do
    let home (static : Bool) : Addr := if static then c else proto
    let field ←
      match m with
      | .method static k f =>
        do
          let key ← toKey (← S.expr env k)
          defineOwn (home static) key
              { value := some (← makeClassMethod env (home static) key "" f), writable := some true,
                enumerable := some false, configurable := some true }
          pure none
      | .getter static k f =>
        do
          let key ← toKey (← S.expr env k)
          defineOwn (home static) key
              { get := some (← makeClassMethod env (home static) key "get " f),
                enumerable := some false, configurable := some true }
          pure none
      | .setter static k f =>
        do
          let key ← toKey (← S.expr env k)
          defineOwn (home static) key
              { set := some (← makeClassMethod env (home static) key "set " f),
                enumerable := some false, configurable := some true }
          pure none
      | .field static k _ =>
        do
          pure (some (static, ← toKey (← S.expr env k)))
      | .staticBlock _ =>
        pure none
    pure (field.toList ++ (← S.members env proto c ms))

def Rule.fields (S : Sem W) : Env → Addr → List (PropertyKey × Expr) → M W Unit
  | _, _, [] => pure ()
  | env, a, (k, init) :: rest => do
    let value ← S.expr env init
    unless init.installsPrivate do
      createData a k value
    S.fields env a rest

def Rule.call (S : Sem W) : Val → Val → List Val → M W Val
  | .host IntrinsicName.reflectSet, _, args =>
    reflectedSetWith (fun run => run) (S.call) args
  | .host IntrinsicName.reflectGet, _, args =>
    reflectedGetWith (fun run => run) (S.call) args
  -- Descriptor operations consume PropertyKeys inside the engine. Keep
  -- symbols intact and let descriptor getters use the smaller call fuel.
  | .host Object.definePropertyHandle, _, args =>
    prim (S.call) .defineProperty args
  | .host IntrinsicName.reflectDefineProperty, _, args =>
    prim (S.call) .reflectDefineProperty args
  | .host IntrinsicName.objectGetOwnPropertyDescriptor, _, args =>
    prim (S.call) .getOwnPropertyDescriptor args
  | .host Object.definePropertiesHandle, _, args =>
    prim (S.call) .defineProperties args
  | .host name, this, args =>
    withArgumentsTag (S.call) (.host name) this <|
      withKeyReflection (S.call) (.host name) (args.headD .undef)
        (dispatchCall (fun run => run) (runLocalCall S.call S.stmts) (S.converse) (.host name) this args)
  | callee, this, args =>
    dispatchCall (fun run => run) (runLocalCall S.call S.stmts) (S.converse) callee this args

def Rule.construct (S : Sem W) : Val → Val → List Val → M W Val
  | newTarget, callee, args =>
    match callee with
    | .obj a => do
      match (← getNonProxyObj a).code with
      | some .derived =>
        constructParent (S.construct newTarget) (← getNonProxyObj a).proto args
      | some (.derivedFields closed fields) =>
        do
          let receiver ← constructParent (S.construct newTarget) (← getNonProxyObj a).proto args
          initDerivedFields (S.fields) closed receiver fields
          pure receiver
      | some (.derivedBody before superArgs body closed fields) =>
        do
          let captured := capturesDerivedReceiver before superArgs
          let env ←
            enterFunction (derivedScope before superArgs body captured) closed .undef args newTarget
          match ← S.stmts env before with
          | .normal =>
            do
              let parent := (← getNonProxyObj a).proto
              let argv ← evalSuperArguments (S.args env) env args superArgs
              -- ECMA-262 selects the superclass before evaluating arguments. V8 can select it after.
              if (← getNonProxyObj a).proto != parent then
                unknown "superclass changed while evaluating super arguments"
              else
                do
                  let receiver ← constructParent (S.construct newTarget) parent argv
                  initCapturedReceiver env receiver captured
                  initDerivedFields (S.fields) closed receiver fields
                  match ← S.stmts { env with this := receiver } body.body with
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
            let proto ← getProp (S.call) newTarget (.str "prototype")
            let this ← constructorReceiver proto
            S.fields { closed with this := .obj this } this fields
            let result ←
              match f.opaqueBody with
              | some (_, _, _, .refused reason) =>
                unknown s!"deferred function {f.name}: {reason}"
              | some (_, _, _, .suspended) =>
                unknown "model: a generator is not a constructor"
              | some (code, part, free, .world) =>
                S.converse code (free.map (closed.vars.lookup ·))
                    (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
              | none =>
                let env ← enterFunction f closed (.obj this) args newTarget
                match ← S.stmts env f.body with
                | .ret value =>
                  pure value
                | _ =>
                  pure .undef
            baseConstructorResult (.obj this) result
      | some (.opaque _ _ _ false) =>
        throwErr .type "not a constructor"
      | some (.opaque code part cells true) =>
        do
          let proto ← getProp (S.call) newTarget (.str "prototype")
          let this ← constructorReceiver proto
          let result ←
            S.converse code cells
              (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
          baseConstructorResult (.obj this) result
      | some (.host name) =>
        if name == IntrinsicName.object && newTarget == .obj a then constructDirectObject a args
        else if name == CollectionKind.map.identity || name == CollectionKind.set.identity then
          constructCollectionParent S.call name newTarget args
        else hostNew (S.converse) name newTarget args
      | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
        throwErr .type "not a constructor"
    | .host name => constructHost (hostNew (S.converse) name newTarget args) name newTarget args
    | _ => throwErr .type "not a constructor"

def Rule.binding (S : Sem W) : Env → DeclKind → BindingPattern → Val → M W Unit
  | env, kind, .name x, value =>
    if kind == .var then writeVar env x value else initVar env x value
  | env, kind, .object props, value =>
    -- RequireObjectCoercible runs before even the first computed key, including
    -- when the pattern has no properties.
    match value with
    | .undef | .null => throwErr .type "cannot destructure undefined or null"
    | _ =>
      props.forM fun (key, field) => do
        let key ← S.expr env key
        let v ← getProp (S.call) value key
        S.binding env kind field v
  | env, kind, .array elements rest, value =>
    bindArrayPattern (S.call) S.fuel (S.binding env kind) elements rest value
  | env, kind, .defaultValue target init, value => do
    let v ←
      if let .undef := value then
        S.expr env init
      else
        pure value
    S.binding env kind target v

def Rule.stmt (S : Sem W) : Env → Stmt → M W Flow
  | env, s =>
    match s with
    | .expr e => do
      let _ ← S.expr env e
      pure .normal
    | .decl .var x e => do
      writeVar env x (← S.expr env e)
      pure .normal
    | .decl _ x e => do
      initVar env x (← S.expr env e)
      pure .normal
    | .bind kind pattern e => do
      S.binding env kind pattern (← S.expr env e)
      pure .normal
    | .varDecl _ | .funDecl _ => pure .normal
    | .ret e => .ret <$> S.expr env e
    | .ite c t e => do
      if ← lift (toBoolean (← S.expr env c) W.hostObject) then
        S.stmt env t
      else
        S.stmt env e
    | .block ss => do
      S.stmts (← enterBlock env ss) ss
    | .loop init test update body postTest => do
      let env ← enterBlock env init
      let _ ← S.stmts env init
      let fresh := (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none
      S.loop (← copyBindings env fresh) fresh test update body postTest
    | .breakScope body => do
      match ← S.stmt env body with
      | .brk =>
        pure .normal
      | result =>
        pure result
    | .forOf kind pattern source body => do
      let declarations := [Stmt.bind kind pattern .undef]
      -- Lexical head names already shadow outer names while the iterable is evaluated.
      let sourceEnv ← enterBlock env declarations
      let cursor ← getIterator (S.call) (← S.expr sourceEnv source)
      loopIterator (S.call)
          (fun value => do
            let iterationEnv ← enterBlock env declarations
            S.binding iterationEnv kind pattern value
            S.stmt iterationEnv body)
          S.fuel cursor
    | .brk => pure .brk
    | .cont => pure .cont
    | .breakTo label => pure (.breakTo label)
    | .continueTo label => pure (.continueTo label)
    | .labelScope label body => do
      match ← S.stmt env body with
      | .breakTo target => if label == target then pure .normal else pure (.breakTo target)
      | result => pure result
    | .labelContinue label body => do
      match ← S.stmt env body with
      | .continueTo target => if label == target then pure .cont else pure (.continueTo target)
      | result => pure result
    | .throw e => do
      throwVal (← S.expr env e)
    | .tryCatch body param handler =>
      catchThrow (S.stmt env body) fun v => do
        let env ←
          match param with
          | some x =>
            declare env [(x, { value := some v, mutable := true })]
          | none =>
            pure env
        S.stmt env handler
    | .tryFinally body finalizer =>
      -- the finalizer runs after a normal end, a jump or a throw; if it jumps or throws itself, that wins
      thenFinally (S.stmt env body) (finishFinally (S.stmt env finalizer) throwVal)
    | .opaque code decls funs free .world => do
      let _ ←
        S.converse code (opaqueCells env decls funs free)
            (.run code 0 (.prim .undef) (← toW env.this) [] false)
      pure .normal
    | .opaque code decls funs free (.closures fns) => do
      initClosures code (opaqueCells env decls funs free) env decls fns (funs.length + 1)
      pure .normal

def Rule.stmts (S : Sem W) : Env → List Stmt → M W Flow
  | _, [] => pure .normal
  | env, s :: ss => continueBody (S.stmt env s) (S.stmts env ss)

def Rule.converse (S : Sem W) : Nat → List (Option Addr) → Told → M W Val
  | code, cells, told =>
    conversationStep (fun run => run) attempt
      (perform (S.call) (fun callee args => S.construct callee callee args) code cells)
      (S.converse code cells) told

def Rule.loop (S : Sem W) : Env → List Name → Expr → Expr → Stmt → Bool → M W Flow
  | env, fresh, test, update, body, postTest => do
    if !(← loopCondition (!postTest) (S.expr env test)) then
      pure .normal
    else
      match ← S.stmt env body with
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
          if !(← loopCondition postTest (S.expr env test)) then
            return .normal
          let env ← copyBindings env fresh
          let _ ← S.expr env update
          S.loop env fresh test update body postTest

section succ

variable (n : Nat)

theorem evalExpr_succ (env : Env) (e : Expr) : evalExpr (n + 1) env e = Rule.expr (Sem.at n : Sem W) env e := by
  rw [evalExpr.eq_def]; rfl

theorem evalArgs_succ (env : Env) (es : List Expr) :
    evalArgs (n + 1) env es = Rule.args (Sem.at n : Sem W) env es := by
  cases es <;> (rw [evalArgs.eq_def]; rfl)

theorem evalTarget_succ (env : Env) (t : Target) :
    evalTarget (n + 1) env t = Rule.target (Sem.at n : Sem W) env t := by
  cases t <;> (rw [evalTarget.eq_def]; rfl)

theorem evalProps_succ (env : Env) (a : Addr) (ps : List PropDef) :
    evalProps (n + 1) env a ps = Rule.props (Sem.at n : Sem W) env a ps := by
  cases ps <;> (rw [evalProps.eq_def]; rfl)

theorem evalMembers_succ (env : Env) (proto c : Addr) (ms : List ClassMember) :
    evalMembers (n + 1) env proto c ms = Rule.members (Sem.at n : Sem W) env proto c ms := by
  cases ms <;> (rw [evalMembers.eq_def]; rfl)

theorem evalFields_succ (env : Env) (a : Addr) (fs : List (PropertyKey × Expr)) :
    evalFields (n + 1) env a fs = Rule.fields (Sem.at n : Sem W) env a fs := by
  cases fs <;> (rw [evalFields.eq_def]; rfl)

theorem callFn_succ (callee this : Val) (args : List Val) :
    callFn (n + 1) callee this args = Rule.call (Sem.at n : Sem W) callee this args := by
  cases callee with
  | host name =>
    by_cases reflectSet : name = IntrinsicName.reflectSet
    · subst name; rfl
    by_cases reflectGet : name = IntrinsicName.reflectGet
    · subst name; rfl
    by_cases reflected : name = IntrinsicName.reflectDefineProperty
    · subst name; rfl
    by_cases define : name = Object.definePropertyHandle
    · subst name; rfl
    by_cases read : name = IntrinsicName.objectGetOwnPropertyDescriptor
    · subst name; rfl
    by_cases defines : name = Object.definePropertiesHandle
    · subst name; rfl
    simp [callFn, Rule.call, Sem.at, reflectSet, reflectGet, reflected, define, read, defines]
  | _ => rw [callFn.eq_def]; rfl

theorem constructTarget_succ (newTarget callee : Val) (args : List Val) :
    constructTarget (n + 1) newTarget callee args = Rule.construct (Sem.at n : Sem W) newTarget callee args := by
  rw [constructTarget.eq_def]; rfl

theorem bindPattern_succ (env : Env) (kind : DeclKind) (p : BindingPattern) (v : Val) :
    bindPattern (n + 1) env kind p v = Rule.binding (Sem.at n : Sem W) env kind p v := by
  cases p <;> (rw [bindPattern.eq_def]; rfl)

theorem execStmt_succ (env : Env) (s : Stmt) : execStmt (n + 1) env s = Rule.stmt (Sem.at n : Sem W) env s := by
  cases s
  case tryCatch body param handler =>
    rw [execStmt.eq_def]
    funext st
    simp only [Rule.stmt, catchThrow, Sem.at]
    cases execStmt n env body st <;> cases param <;> rfl
  case tryFinally body finalizer =>
    rw [execStmt.eq_def]
    funext st
    simp only [Rule.stmt, thenFinally, Sem.at]
    cases execStmt n env body st <;> rfl
  case decl kind x e => cases kind <;> (rw [execStmt.eq_def]; rfl)
  case «opaque» code decls funs free run => cases run <;> (rw [execStmt.eq_def]; rfl)
  all_goals (rw [execStmt.eq_def]; rfl)

theorem execStmts_succ (env : Env) (ss : List Stmt) :
    execStmts (n + 1) env ss = Rule.stmts (Sem.at n : Sem W) env ss := by
  cases ss <;> (rw [execStmts.eq_def]; rfl)

theorem converse_succ (code : Nat) (cells : List (Option Addr)) (told : Told) :
    converse (n + 1) code cells told = Rule.converse (Sem.at n : Sem W) code cells told := by
  rw [converse.eq_def]; rfl

theorem loop_succ (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool) :
    loop (n + 1) env fresh test update body postTest =
      Rule.loop (Sem.at n : Sem W) env fresh test update body postTest := by
  rw [loop.eq_def]; rfl

end succ

end CoreJS

end
