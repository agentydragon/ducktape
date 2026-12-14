module

public import EsmSplit.CoreJS.Eval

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
-/

namespace CoreJS.Machine

variable {W : World}

/-- What a finished control hands to the frame below it. -/
inductive Ret where
  | val (v : Val)
  | vals (vs : List Val)
  | ref (r : Ref)
  | unit
  | flow (f : Flow)
  | keys (ks : List (Bool × PropertyKey))

/-- What the machine does next. -/
inductive Control where
  | expr (env : Env) (e : Expr)
  /-- An argument or element list, spreads expanded: `vals`. -/
  | args (env : Env) (es : List Expr)
  | target (env : Env) (t : Target)
  /-- The rest of an object literal's properties on the object at `a`: `unit`. -/
  | props (env : Env) (a : Addr) (ps : List PropDef)
  /-- The rest of a class body: the field keys, as `evalMembers`. -/
  | members (env : Env) (proto c : Addr) (ms : List ClassMember)
  /-- The rest of the fields to define on the object at `a`: `unit`. -/
  | fields (env : Env) (a : Addr) (fs : List (PropertyKey × Expr))
  /-- The rest of an optional chain, as `evalChain`. -/
  | chain (env : Env) (steps : List (ChainStep Expr)) (value receiver : Val) (shorted : Bool)
  | bind (env : Env) (kind : DeclKind) (pattern : BindingPattern) (value : Val)
  /-- The rest of an object pattern's properties, read from `value`. -/
  | bindProps (env : Env) (kind : DeclKind) (props : List (Expr × BindingPattern)) (value : Val)
  /-- The rest of an array pattern's elements (`bindArrayElements`), then its rest element. -/
  | bindElems (env : Env) (kind : DeclKind) (elements : List (Option BindingPattern))
      (cursor : Option IteratorCursor) (rest : Option BindingPattern)
  /-- An array pattern's rest element, after its elements (`bindArrayPattern`). -/
  | bindRest (env : Env) (kind : DeclKind) (cursor : Option IteratorCursor) (rest : Option BindingPattern)
  | stmt (env : Env) (s : Stmt)
  | stmts (env : Env) (ss : List Stmt)
  /-- A loop turn, as `loop`. -/
  | loop (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  /-- The next turn of a `for … of` loop over `cursor`, as `loopIterator`. -/
  | forOfNext (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (cursor : IteratorCursor)
  /-- One turn of a `for … of` loop on `value`: its scope, binding and body. -/
  | forOfTurn (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (value : Val)
  | ret (r : Ret)
  | raise (v : Val)

/-- An evaluation context that waits for the control above it. -/
inductive Frame where
  -- expressions
  | objectDone (a : Addr)
  | arrayDone
  | baseClassMembers (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (members : List ClassMember)
      (c : Addr) (closed : Env)
  | derivedParent (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
      (ctor : Option (List Stmt × SuperCall × Func))
  | derivedMembers (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
      (ctor : Option (List Stmt × SuperCall × Func)) (c : Addr) (ctorEnv : Env)
  | getBase (env : Env) (k : Expr)
  | getKey (base : Val)
  | superGetKey (env : Env)
  | chainBase (env : Env) (steps : List (ChainStep Expr)) (superReceiver : Bool)
  | chainGet (env : Env) (steps : List (ChainStep Expr)) (value : Val)
  | chainCall (env : Env) (steps : List (ChainStep Expr)) (value receiver : Val)
  | hasKey (env : Env) (o : Expr)
  | hasBase (key : Val)
  | deleteBase (env : Env) (k : Expr)
  | deleteKey (base : Val)
  | assignTarget (env : Env) (rhs : Expr)
  | assignPut (env : Env) (r : Ref)
  | assignOpTarget (env : Env) (op : BinOp) (rhs : Expr)
  | assignOpRhs (env : Env) (r : Ref) (op : BinOp) (old : Val)
  | assignLogicalTarget (env : Env) (op : LogOp) (rhs : Expr)
  | updateTarget (env : Env) (inc pre : Bool)
  | callCallee (env : Env) (args : List Expr)
  | callArgs (callee this : Val)
  | methodBase (env : Env) (k : Expr) (args : List Expr)
  | methodKey (env : Env) (base : Val) (args : List Expr)
  | superCallKey (env : Env) (args : List Expr)
  | newCallee (env : Env) (args : List Expr)
  | newArgs (callee : Val)
  | primArgs (p : Prim)
  | unaryOperand (op : UnOp)
  | binaryLeft (env : Env) (op : BinOp) (b : Expr)
  | binaryRight (op : BinOp) (x : Val)
  | logicalLeft (env : Env) (op : LogOp) (b : Expr)
  | condTest (env : Env) (t e : Expr)
  | seqLeft (env : Env) (b : Expr)
  -- argument lists and targets
  | argHead (env : Env) (spread : Bool) (es : List Expr)
  | argTail (vs : List Val)
  | targetBase (env : Env) (k : Expr)
  | targetKey (base : Val)
  | targetSuperKey (env : Env)
  -- object literals, class bodies and fields
  | propsRest (env : Env) (a : Addr) (ps : List PropDef)
  | propKey (env : Env) (a : Addr) (p : PropDef)
  | propValue (a : Addr) (key : PropertyKey)
  | propSpread (a : Addr) (excluded : List Name)
  | propProto (a : Addr)
  | memberKey (env : Env) (proto c : Addr) (m : ClassMember) (ms : List ClassMember)
  | membersCons (field : Option (Bool × PropertyKey))
  | fieldValue (env : Env) (a : Addr) (k : PropertyKey) (init : Expr) (rest : List (PropertyKey × Expr))
  -- binding patterns
  | bindPropKey (env : Env) (kind : DeclKind) (field : BindingPattern) (rest : List (Expr × BindingPattern))
      (value : Val)
  | bindPropsRest (env : Env) (kind : DeclKind) (rest : List (Expr × BindingPattern)) (value : Val)
  /-- Catches a throw of an element's binding to close the iterator (`bindArrayElements`). -/
  | bindElemGuard (env : Env) (kind : DeclKind) (elements : List (Option BindingPattern))
      (cursor : Option IteratorCursor) (rest : Option BindingPattern)
  | bindDefault (env : Env) (kind : DeclKind) (pattern : BindingPattern)
  -- statements
  | exprStmt
  | declStmt (env : Env) (kind : DeclKind) (x : Name)
  | bindStmt (env : Env) (kind : DeclKind) (pattern : BindingPattern)
  | unitNormal
  | retStmt
  | iteTest (env : Env) (t e : Stmt)
  | loopInit (env : Env) (init : List Stmt) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopTest (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopBody (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopPostTest (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopUpdate (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | breakScope
  | forOfSource (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt)
  | forOfBound (env : Env) (body : Stmt)
  /-- Catches a turn's completion and throw to close the iterator (`loopIterator`). -/
  | forOfTurn (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (cursor : IteratorCursor)
  | labelScope (label : Name)
  | labelContinue (label : Name)
  | throwStmt
  /-- Catches a throw of the protected statement. -/
  | catch (env : Env) (param : Option Name) (handler : Stmt)
  /-- Catches every completion of the protected statement to run the finalizer. -/
  | finally (env : Env) (finalizer : Stmt)
  | afterFinally (body : Except Val Flow)
  | stmtsRest (env : Env) (ss : List Stmt)

abbrev Config := Control × List Frame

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

/-- A throw of `m` becomes the control, over `k`. -/
def guarded (k : List Frame) (m : M W Config) : M W Config := do
  match ← attempt m with
  | .ok c => pure c
  | .error v => pure (.raise v, k)

def give (k : List Frame) (r : Ret) : M W Config :=
  pure (.ret r, k)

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
def loopAdvance (k : List Frame) (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt)
    (postTest : Bool) : M W Config := do
  let env ← copyBindings env fresh
  pure (.expr env update, .loopUpdate env fresh test update body postTest :: k)

/-- Start evaluating a control over the stack `k`. -/
def enter (h : Hooks W) (k : List Frame) : Control → M W Config
  | .expr env e =>
    match e with
    | .undef => give k (.val .undef)
    | .null => give k (.val .null)
    | .bool b => give k (.val (.bool b))
    | .num x => give k (.val (.num x))
    | .str s => give k (.val (.str s))
    | .regexp data => do give k (.val (.obj (← alloc (regexpObject data))))
    | .var x => do give k (.val (← readVar env x))
    | .host name => give k (.val (.host name))
    | .this => give k (.val env.this)
    | .func f => do give k (.val (← makeFunc env f))
    | .obj props => do
      let a ← alloc { proto := some objectProto, props := [] }
      pure (.props env a props, .objectDone a :: k)
    | .arr elems => pure (.args env elems, .arrayDone :: k)
    | .spreadArg _ => unknown "spread outside an element or argument list"
    | .cls name self ctor members => do
      let env ← selfScope env self name.spelling
      let (proto, c, closed) ← baseClassStart env name ctor members
      pure (.members env proto c members, .baseClassMembers env name self ctor members c closed :: k)
    | .derived name self parent members ctor => do
      let env ← selfScope env self name.spelling
      pure (.expr env parent, .derivedParent env name self members ctor :: k)
    | .get o key => pure (.expr env o, .getBase env key :: k)
    | .getSuper key => pure (.expr env key, .superGetKey env :: k)
    | .chain base steps superReceiver => pure (.expr env base, .chainBase env steps superReceiver :: k)
    | .hasProp key o => pure (.expr env key, .hasKey env o :: k)
    | .delete o key => pure (.expr env o, .deleteBase env key :: k)
    | .assign t rhs => pure (.target env t, .assignTarget env rhs :: k)
    | .assignOp t op rhs => pure (.target env t, .assignOpTarget env op rhs :: k)
    | .assignLogical t op rhs => pure (.target env t, .assignLogicalTarget env op rhs :: k)
    | .update t inc pre => pure (.target env t, .updateTarget env inc pre :: k)
    | .call f args => pure (.expr env f, .callCallee env args :: k)
    | .callMethod o key args => pure (.expr env o, .methodBase env key args :: k)
    | .callSuper key args => pure (.expr env key, .superCallKey env args :: k)
    | .new f args => pure (.expr env f, .newCallee env args :: k)
    | .prim p args => pure (.args env args, .primArgs p :: k)
    | .unary .typeof (.var x) =>
      if (env.vars.lookup x).isNone then give k (.val (.str "undefined"))
      else do
        let v ← readVar env x
        give k (.val (← lift (unop (← getState) .typeof v)))
    | .unary op a => pure (.expr env a, .unaryOperand op :: k)
    | .binary op a b => pure (.expr env a, .binaryLeft env op b :: k)
    | .logical op a b => pure (.expr env a, .logicalLeft env op b :: k)
    | .cond c t e => pure (.expr env c, .condTest env t e :: k)
    | .seq a b => pure (.expr env a, .seqLeft env b :: k)
  | .args _ [] => give k (.vals [])
  | .args env (e :: es) =>
    let (spread, operand) := e.argument
    pure (.expr env operand, .argHead env spread es :: k)
  | .target _ (.var x) => give k (.ref (.name x))
  | .target _ (.frozen x) => give k (.ref (.frozen x))
  | .target env (.member o key) => pure (.expr env o, .targetBase env key :: k)
  | .target env (.superMember key) => pure (.expr env key, .targetSuperKey env :: k)
  | .props _ _ [] => give k .unit
  | .props env a (p :: ps) =>
    let k := .propsRest env a ps :: k
    match p with
    | .init key v => pure (.expr env key, .propKey env a (.init key v) :: k)
    | .method key f => pure (.expr env key, .propKey env a (.method key f) :: k)
    | .getter key f => pure (.expr env key, .propKey env a (.getter key f) :: k)
    | .setter key f => pure (.expr env key, .propKey env a (.setter key f) :: k)
    | .spread source excluded => pure (.expr env source, .propSpread a excluded :: k)
    | .proto v => pure (.expr env v, .propProto a :: k)
  | .members _ _ _ [] => give k (.keys [])
  | .members env proto c (m :: ms) =>
    match m with
    | .method _ key _ | .getter _ key _ | .setter _ key _ | .field _ key _ =>
      pure (.expr env key, .memberKey env proto c m ms :: k)
    | .staticBlock _ => pure (.members env proto c ms, .membersCons none :: k)
  | .fields _ _ [] => give k .unit
  | .fields env a ((key, init) :: rest) => pure (.expr env init, .fieldValue env a key init rest :: k)
  | .chain _ [] value _ _ => give k (.val value)
  | .chain env (.boundary :: tail) value receiver _ => pure (.chain env tail value receiver false, k)
  | .chain env (_ :: tail) value receiver true => pure (.chain env tail value receiver true, k)
  | .chain env (.guard :: tail) value receiver false => do
    if ← lift (shortCircuits .nullish value W.hostObject) then
      pure (.chain env tail value receiver false, k)
    else
      pure (.chain env tail .undef .undef true, k)
  | .chain env (.get key :: tail) value _ false => pure (.expr env key, .chainGet env tail value :: k)
  | .chain env (.call argv :: tail) value receiver false =>
    pure (.args env argv, .chainCall env tail value receiver :: k)
  | .bind env kind (.name x) value => do
    if kind == .var then writeVar env x value else initVar env x value
    give k .unit
  | .bind env kind (.object props) value =>
    match value with
    | .undef | .null => throwErr .type "cannot destructure undefined or null"
    | _ => pure (.bindProps env kind props value, k)
  | .bind env kind (.array elements rest) value => do
    let cursor ← getIterator h.call value
    pure (.bindElems env kind elements (some cursor) rest, k)
  | .bind env kind (.defaultValue target init) value =>
    if let .undef := value then
      pure (.expr env init, .bindDefault env kind target :: k)
    else
      pure (.bind env kind target value, k)
  | .bindProps _ _ [] _ => give k .unit
  | .bindProps env kind ((key, field) :: rest) value =>
    pure (.expr env key, .bindPropKey env kind field rest value :: k)
  | .bindElems env kind [] cursor rest => pure (.bindRest env kind cursor rest, k)
  | .bindElems env kind (pattern :: elements) cursor rest => do
    let result ← cursor.elim (pure none) (fun cursor => iteratorStep h.call cursor pattern.isSome)
    let value := (result.map Prod.fst).getD .undef
    let next := result.map Prod.snd
    match pattern with
    | none => pure (.bindElems env kind elements next rest, k)
    | some p => pure (.bind env kind p value, .bindElemGuard env kind elements next rest :: k)
  | .bindRest _ _ none none => give k .unit
  | .bindRest _ _ (some cursor) none => do
    iteratorClose h.call cursor (.ok ())
    give k .unit
  | .bindRest env kind next (some p) => do
    let values ← next.elim (pure []) (collectIterator h.call h.fuel)
    pure (.bind env kind p (.obj (← alloc (arrayObject values))), k)
  | .stmt env s =>
    match s with
    | .expr e => pure (.expr env e, .exprStmt :: k)
    | .decl kind x e => pure (.expr env e, .declStmt env kind x :: k)
    | .bind kind pattern e => pure (.expr env e, .bindStmt env kind pattern :: k)
    | .varDecl _ | .funDecl _ => give k (.flow .normal)
    | .ret e => pure (.expr env e, .retStmt :: k)
    | .ite c t e => pure (.expr env c, .iteTest env t e :: k)
    | .block ss => do pure (.stmts (← enterBlock env ss) ss, k)
    | .loop init test update body postTest => do
      let env ← enterBlock env init
      pure (.stmts env init, .loopInit env init test update body postTest :: k)
    | .breakScope body => pure (.stmt env body, .breakScope :: k)
    | .forOf kind pattern source body => do
      let sourceEnv ← enterBlock env [Stmt.bind kind pattern .undef]
      pure (.expr sourceEnv source, .forOfSource env kind pattern body :: k)
    | .brk => give k (.flow .brk)
    | .cont => give k (.flow .cont)
    | .breakTo label => give k (.flow (.breakTo label))
    | .continueTo label => give k (.flow (.continueTo label))
    | .labelScope label body => pure (.stmt env body, .labelScope label :: k)
    | .labelContinue label body => pure (.stmt env body, .labelContinue label :: k)
    | .throw e => pure (.expr env e, .throwStmt :: k)
    | .tryCatch body param handler => pure (.stmt env body, .catch env param handler :: k)
    | .tryFinally body finalizer => pure (.stmt env body, .finally env finalizer :: k)
    | .opaque code decls funs free .world => do
      let _ ←
        h.converse code (opaqueCells env decls funs free)
            (.run code 0 (.prim .undef) (← toW env.this) [] false)
      give k (.flow .normal)
    | .opaque code decls funs free (.closures fns) => do
      initClosures code (opaqueCells env decls funs free) env decls fns (funs.length + 1)
      give k (.flow .normal)
  | .stmts _ [] => give k (.flow .normal)
  | .stmts env (s :: ss) => pure (.stmt env s, .stmtsRest env ss :: k)
  | .loop env fresh test update body postTest =>
    if postTest then
      pure (.stmt env body, .loopBody env fresh test update body postTest :: k)
    else
      pure (.expr env test, .loopTest env fresh test update body postTest :: k)
  | .forOfNext env kind pattern body cursor => do
    let some (value, next) ← iteratorStep h.call cursor | give k (.flow .normal)
    pure (.forOfTurn env kind pattern body value, .forOfTurn env kind pattern body next :: k)
  | .forOfTurn env kind pattern body value => do
    let iterationEnv ← enterBlock env [Stmt.bind kind pattern .undef]
    pure (.bind iterationEnv kind pattern value, .forOfBound iterationEnv body :: k)
  | .ret r => give k r
  | .raise v => pure (.raise v, k)

/-- Hand the result `r` to the frame `f` over `k`. -/
def resume (h : Hooks W) (k : List Frame) (r : Ret) : Frame → M W Config
  | .objectDone a => do r.unit?; give k (.val (.obj a))
  | .arrayDone => do give k (.val (.obj (← alloc (arrayObject (← r.vals?)))))
  | .baseClassMembers env name self ctor members c closed => do
    give k (.val (← baseClassFinish h.expr env name self ctor members c closed (← r.keys?)))
  | .derivedParent env name self members ctor => do
    let parents ← classParents h.call (← r.val?)
    let (proto, c, ctorEnv) ← derivedClassStart env name parents ctor
    pure (.members env proto c members, .derivedMembers env name self members ctor c ctorEnv :: k)
  | .derivedMembers env name self members ctor c ctorEnv => do
    give k (.val (← derivedClassFinish h.expr env name self members ctor c ctorEnv (← r.keys?)))
  | .getBase env key => do pure (.expr env key, .getKey (← r.val?) :: k)
  | .getKey base => do give k (.val (← getProp h.call base (← r.val?)))
  | .superGetKey env => do give k (.val (← getSuperProp h.call env.home env.this (← r.val?)))
  | .chainBase env steps superReceiver => do
    pure (.chain env steps (← r.val?) (if superReceiver then env.this else .undef) false, k)
  | .chainGet env tail value => do
    let property ← getProp h.call value (← r.val?)
    pure (.chain env tail property value false, k)
  | .chainCall env tail value receiver => do
    let result ← h.call value receiver (← r.vals?)
    pure (.chain env tail result .undef false, k)
  | .hasKey env o => do pure (.expr env o, .hasBase (← r.val?) :: k)
  | .hasBase key => do give k (.val (← hasProp key (← r.val?)))
  | .deleteBase env key => do pure (.expr env key, .deleteKey (← r.val?) :: k)
  | .deleteKey base => do give k (.val (← deleteProp base (← r.val?)))
  | .assignTarget env rhs => do pure (.expr env rhs, .assignPut env (← r.ref?) :: k)
  | .assignPut env ref => do
    let v ← r.val?
    putRef h.call env ref v
    give k (.val v)
  | .assignOpTarget env op rhs => do
    let ref ← r.ref?
    let old ← getRef h.call env ref
    pure (.expr env rhs, .assignOpRhs env ref op old :: k)
  | .assignOpRhs env ref op old => do
    let v ← lift (binop op old (← r.val?) W.hostObject)
    putRef h.call env ref v
    give k (.val v)
  | .assignLogicalTarget env op rhs => do
    let ref ← r.ref?
    let old ← getRef h.call env ref
    if ← lift (shortCircuits op old W.hostObject) then
      give k (.val old)
    else
      pure (.expr env rhs, .assignPut env ref :: k)
  | .updateTarget env inc pre => do
    let ref ← r.ref?
    match ← getRef h.call env ref with
    | .bigint old =>
      let new := if inc then old + 1 else old - 1
      putRef h.call env ref (.bigint new)
      give k (.val (.bigint (if pre then new else old)))
    | v =>
      let old ← lift (toNumber v)
      let new := if inc then old + 1.0 else old - 1.0
      putRef h.call env ref (.num new)
      give k (.val (.num (if pre then new else old)))
  | .callCallee env args => do pure (.args env args, .callArgs (← r.val?) .undef :: k)
  | .callArgs callee this => do give k (.val (← h.call callee this (← r.vals?)))
  | .methodBase env key args => do pure (.expr env key, .methodKey env (← r.val?) args :: k)
  | .methodKey env base args => do
    let callee ← getProp h.call base (← r.val?)
    pure (.args env args, .callArgs callee base :: k)
  | .superCallKey env args => do
    let callee ← getSuperProp h.call env.home env.this (← r.val?)
    pure (.args env args, .callArgs callee env.this :: k)
  | .newCallee env args => do pure (.args env args, .newArgs (← r.val?) :: k)
  | .newArgs callee => do give k (.val (← h.construct callee callee (← r.vals?)))
  | .primArgs p => do give k (.val (← prim h.call p (← r.vals?)))
  | .unaryOperand op => do
    let v ← r.val?
    give k (.val (← lift (unop (← getState) op v)))
  | .binaryLeft env op b => do pure (.expr env b, .binaryRight op (← r.val?) :: k)
  | .binaryRight op x => do give k (.val (← lift (binop op x (← r.val?) W.hostObject)))
  | .logicalLeft env op b => do
    let x ← r.val?
    if ← lift (shortCircuits op x W.hostObject) then give k (.val x) else pure (.expr env b, k)
  | .condTest env t e => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then pure (.expr env t, k) else pure (.expr env e, k)
  | .seqLeft env b => do
    let _ ← r.val?
    pure (.expr env b, k)
  | .argHead env spread es => do
    let v ← r.val?
    let values ← if spread then iteratorValues h.fuel h.call v else pure [v]
    pure (.args env es, .argTail values :: k)
  | .argTail vs => do give k (.vals (vs ++ (← r.vals?)))
  | .targetBase env key => do pure (.expr env key, .targetKey (← r.val?) :: k)
  | .targetKey base => do give k (.ref (.prop base (← r.val?)))
  | .targetSuperKey env => do
    let key ← r.val?
    let some home := env.home | unknown "super property requires a home object"
    give k (.ref (.superProp home (← getNonProxyObj home).proto env.this key))
  | .propsRest env a ps => do
    r.unit?
    pure (.props env a ps, k)
  | .propKey env a p => do
    let key ← toKey (← r.val?)
    match p with
    | .init _ v => pure (.expr env v, .propValue a key :: k)
    | .method _ f =>
      createData a key (← makeClassMethod env a key "" f)
      give k .unit
    | .getter _ f =>
      defineOwn a key
          { get := some (← makeClassMethod env a key "get " f), enumerable := some true,
            configurable := some true }
      give k .unit
    | .setter _ f =>
      defineOwn a key
          { set := some (← makeClassMethod env a key "set " f), enumerable := some true,
            configurable := some true }
      give k .unit
    | _ => mismatch
  | .propValue a key => do
    createData a key (← r.val?)
    give k .unit
  | .propSpread a excluded => do
    copySpread h.call a excluded (← r.val?)
    give k .unit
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
    give k .unit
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
    pure (.members env proto c ms, .membersCons field :: k)
  | .membersCons field => do give k (.keys (field.toList ++ (← r.keys?)))
  | .fieldValue env a key init rest => do
    let v ← r.val?
    unless init.installsPrivate do
      createData a key v
    pure (.fields env a rest, k)
  | .bindPropKey env kind field rest value => do
    let v ← getProp h.call value (← r.val?)
    pure (.bind env kind field v, .bindPropsRest env kind rest value :: k)
  | .bindPropsRest env kind rest value => do
    r.unit?
    pure (.bindProps env kind rest value, k)
  | .bindElemGuard env kind elements cursor rest => do
    r.unit?
    pure (.bindElems env kind elements cursor rest, k)
  | .bindDefault env kind target => do pure (.bind env kind target (← r.val?), k)
  | .exprStmt => do
    let _ ← r.val?
    give k (.flow .normal)
  | .declStmt env kind x => do
    let v ← r.val?
    if kind == .var then writeVar env x v else initVar env x v
    give k (.flow .normal)
  | .bindStmt env kind pattern => do pure (.bind env kind pattern (← r.val?), .unitNormal :: k)
  | .unitNormal => do
    r.unit?
    give k (.flow .normal)
  | .retStmt => do give k (.flow (.ret (← r.val?)))
  | .iteTest env t e => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then pure (.stmt env t, k) else pure (.stmt env e, k)
  | .loopInit env init test update body postTest => do
    let _ ← r.flow?
    let fresh := (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none
    pure (.loop (← copyBindings env fresh) fresh test update body postTest, k)
  | .loopTest env fresh test update body postTest => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then
      pure (.stmt env body, .loopBody env fresh test update body postTest :: k)
    else
      give k (.flow .normal)
  | .loopBody env fresh test update body postTest => do
    match ← r.flow? with
    | .brk => give k (.flow .normal)
    | .ret v => give k (.flow (.ret v))
    | .breakTo target => give k (.flow (.breakTo target))
    | .continueTo target => give k (.flow (.continueTo target))
    | _ =>
      if postTest then
        pure (.expr env test, .loopPostTest env fresh test update body postTest :: k)
      else
        loopAdvance k env fresh test update body postTest
  | .loopPostTest env fresh test update body postTest => do
    if ← lift (toBoolean (← r.val?) W.hostObject) then
      loopAdvance k env fresh test update body postTest
    else
      give k (.flow .normal)
  | .loopUpdate env fresh test update body postTest => do
    let _ ← r.val?
    pure (.loop env fresh test update body postTest, k)
  | .breakScope => do
    match ← r.flow? with
    | .brk => give k (.flow .normal)
    | flow => give k (.flow flow)
  | .forOfSource env kind pattern body => do
    let cursor ← getIterator h.call (← r.val?)
    pure (.forOfNext env kind pattern body cursor, k)
  | .forOfBound env body => do
    r.unit?
    pure (.stmt env body, k)
  | .forOfTurn env kind pattern body next => do
    match ← r.flow? with
    | .normal | .cont => pure (.forOfNext env kind pattern body next, k)
    | .brk => do give k (.flow (← iteratorClose h.call next (.ok .normal)))
    | .ret v => do give k (.flow (← iteratorClose h.call next (.ok (.ret v))))
    | .breakTo label => do give k (.flow (← iteratorClose h.call next (.ok (.breakTo label))))
    | .continueTo label => do give k (.flow (← iteratorClose h.call next (.ok (.continueTo label))))
  | .labelScope label => do
    match ← r.flow? with
    | .breakTo target => give k (.flow (if label == target then .normal else .breakTo target))
    | flow => give k (.flow flow)
  | .labelContinue label => do
    match ← r.flow? with
    | .continueTo target => give k (.flow (if label == target then .cont else .continueTo target))
    | flow => give k (.flow flow)
  | .throwStmt => do throwVal (← r.val?)
  | .catch _ _ _ => do give k (.flow (← r.flow?))
  | .finally env finalizer => do pure (.stmt env finalizer, .afterFinally (.ok (← r.flow?)) :: k)
  | .afterFinally body => do
    match ← r.flow? with
    | .normal =>
      match body with
      | .ok flow => give k (.flow flow)
      | .error reason => throwVal reason
    | jump => give k (.flow jump)
  | .stmtsRest env ss => do
    match ← r.flow? with
    | .normal => pure (.stmts env ss, k)
    | jump => give k (.flow jump)

/-- A throw `v` reaches the frame `f` over `k`. Only the frames that catch do anything; the others are dropped. -/
def unwind (h : Hooks W) (k : List Frame) (v : Val) : Frame → M W Config
  | .catch env param handler => do
    let env ←
      match param with
      | some x => declare env [(x, { value := some v, mutable := true })]
      | none => pure env
    pure (.stmt env handler, k)
  | .finally env finalizer => pure (.stmt env finalizer, .afterFinally (.error v) :: k)
  | .bindElemGuard _ _ _ none _ => throwVal v
  | .bindElemGuard env kind _ (some cursor) rest => do
    let next ← (iteratorClose h.call cursor (.error v) : M W (Option IteratorCursor))
    pure (.bindRest env kind next rest, k)
  | .forOfTurn _ _ _ _ next => do give k (.flow (← iteratorClose h.call next (.error v)))
  | _ => pure (.raise v, k)

/-- One step. A throw of the step's runtime operations becomes the control, over the frames below the step. -/
def step (h : Hooks W) : Config → M W Config
  | (.ret r, f :: k) => guarded k (resume h k r f)
  | (.raise v, f :: k) => guarded k (unwind h k v f)
  | (c, k) => guarded k (enter h k c)

/-- Ends with the result of a finished machine, or the throw that left it. -/
def Config.finished? : Config → Option (M W Ret)
  | (.ret r, []) => some (pure r)
  | (.raise v, []) => some (throwVal v)
  | _ => none

mutual
/-- `callFn` on the machine. -/
def call : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, .host IntrinsicName.reflectSet, _, args =>
    reflectedSetWith (fun run => run) (call n) args
  | n + 1, .host IntrinsicName.reflectGet, _, args =>
    reflectedGetWith (fun run => run) (call n) args
  | n + 1, .host Object.definePropertyHandle, _, args =>
    prim (call n) .defineProperty args
  | n + 1, .host IntrinsicName.objectGetOwnPropertyDescriptor, _, args =>
    prim (call n) .getOwnPropertyDescriptor args
  | n + 1, .host Object.definePropertiesHandle, _, args =>
    prim (call n) .defineProperties args
  | n + 1, .host name, this, args =>
    withArgumentsTag (call n) (.host name) this <|
      withKeyReflection (call n) (.host name) (args.headD .undef)
        (dispatchCall (fun run => run)
          (runLocalCall fun env ss => run n (.stmts env ss, []) >>= Ret.flow?)
          (converse n) (.host name) this args)
  | n + 1, callee, this, args =>
    dispatchCall (fun run => run)
      (runLocalCall fun env ss => run n (.stmts env ss, []) >>= Ret.flow?)
      (converse n) callee this args
/-- `constructTarget` on the machine. -/
def construct : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, newTarget, callee, args =>
    let body (env : Env) (ss : List Stmt) : M W Flow := run n (.stmts env ss, []) >>= Ret.flow?
    let fields (env : Env) (a : Addr) (fs : List (PropertyKey × Expr)) : M W Unit :=
      run n (.fields env a fs, []) >>= Ret.unit?
    match callee with
    | .obj a => do
      match (← getNonProxyObj a).code with
      | some .derived =>
        constructParent (construct n newTarget) (← getNonProxyObj a).proto args
      | some (.derivedFields closed fs) =>
        do
          let receiver ← constructParent (construct n newTarget) (← getNonProxyObj a).proto args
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
                evalSuperArguments (fun es => run n (.args env es, []) >>= Ret.vals?) env args superArgs
              if (← getNonProxyObj a).proto != parent then
                unknown "superclass changed while evaluating super arguments"
              else
                do
                  let receiver ← constructParent (construct n newTarget) parent argv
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
            let proto ← getProp (call n) newTarget (.str "prototype")
            let this ← constructorReceiver proto
            fields { closed with this := .obj this } this fs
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
          let proto ← getProp (call n) newTarget (.str "prototype")
          let this ← constructorReceiver proto
          let result ←
            converse n code cells
              (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
          baseConstructorResult (.obj this) result
      | some (.host name) =>
        hostNew (converse n) name newTarget args
      | some (.awaitResume ..) | none =>
        throwErr .type "not a constructor"
    | .host name => constructHost (hostNew (converse n) name newTarget args) name newTarget args
    | _ => throwErr .type "not a constructor"
/-- `converse` on the machine. -/
def converse : Nat → Nat → List (Option Addr) → Told → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, code, cells, told =>
    conversationStep (fun run => run) attempt
      (perform (call n) (fun callee args => construct n callee callee args) code cells)
      (converse n code cells) told
/-- Run the machine from `c` for at most `n` steps. -/
def run : Nat → Config → M W Ret
  | 0, _ => outOfFuel
  | n + 1, c =>
    match c.finished? with
    | some r => r
    | none => do
      let hooks : Hooks W :=
        { call := call n, construct := construct n, converse := converse n,
          expr := fun env e => run n (.expr env e, []) >>= Ret.val?, fuel := n }
      run n (← step hooks c)
end

/-- A statement on a machine of its own. -/
def execStmt (fuel : Nat) (env : Env) (s : Stmt) : M W Flow :=
  run fuel (.stmt env s, []) >>= Ret.flow?

/-- `runUnits` on the machine. -/
def runUnits (fuel : Nat) : List LinkedUnit → M W Unit
  | [] => pure ()
  | (id, s, env) :: rest => do
    let _ ← inRegion id (execStmt fuel env s)
    runUnits fuel rest

/-- `runProgram` on the machine: each top-level statement takes at most `fuel` steps. -/
def runProgram (W : World) (display : Display) (fuel : Nat) (P : Program) : Res W Unit :=
  (do
      runUnits fuel (unitsOf (← link P)))
    (initialState W P.regions display)

end CoreJS.Machine

end
