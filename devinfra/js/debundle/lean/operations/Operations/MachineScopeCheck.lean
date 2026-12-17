module

public import Operations.MachineArguments
public import Operations.MachineScope
public import Operations.MachineScopeAssign
public import Operations.MachineScopeBinding
public import Operations.MachineScopeCall
public import Operations.MachineScopeChain
public import Operations.MachineScopeClass
public import Operations.MachineScopeLogic
public import Operations.MachineScopeLoop
public import Operations.MachineScopeMethod
public import Operations.MachineScopeReference
public import Operations.MachineScopeStatements
public import Operations.OrderedObject
public import EsmSplit.CoreJS.PrimitiveLiteral

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Immediate)

variable {w : World} {e e' : Env}

theorem Scoped.literal {a : Expr} {v : Val} (hit : a.literalValue? = some v) : Scoped a := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    cases a <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;>
      subst v <;> exact ret.value n _

/-- A lowered host handle enters the continuation directly, without a lookup. -/
theorem Scoped.host (name : String) : Scoped (.host name) := by
  intro w e e' _ k l ret n
  cases n with
  | zero => rfl
  | succ n => exact ret.value n (.host name)

theorem Scoped.nullary (p : Prim) : Scoped (.prim p []) := by
  intro w e e' agree k l ret
  exact ret.nullary p

mutual
/-- Build evidence bottom up; no value, descriptor, or world is inspected. -/
def check : (a : Expr) → Option (PLift (Scoped a))
  | .regexp data => some ⟨Scoped.regexp data⟩
  | .host name => some ⟨Scoped.host name⟩
  | .this => some ⟨by
    intro w e e' agree k l ret n
    cases n with
    | zero => rfl
    | succ n =>
      change (Machine.run n (.ret (.val e.this), k) : M w Ret) = Machine.run n (.ret (.val e'.this), l)
      rw [agree.this]
      exact ret.value n _⟩
  | .var x => some ⟨by
    intro w e e' agree k l ret
    exact Immediate.eval (.named (agree.vars x (by simp [Expr.free]))) ret⟩
  | .func f => some ⟨by
    intro w e e' agree k l ret
    exact Immediate.eval (.inlineFunc agree) ret⟩
  | .prim p es => do
    if pause : p = .awaitValue then none
    else
      let ⟨args⟩ ← Args.check es
      return ⟨Scoped.primitive pause args⟩
  | .cls name self ctor ms => do
    let ⟨members⟩ ← checkElements ms
    return ⟨Scoped.cls name self ctor members⟩
  | .derived name self parent ms ctor => do
    let ⟨heritage⟩ ← check parent
    let ⟨members⟩ ← checkElements ms
    return ⟨Scoped.derived name self heritage members ctor⟩
  | .get base key => do
    let ⟨left⟩ ← check base
    let ⟨right⟩ ← check key
    return ⟨left.get right⟩
  | .getSuper key => do
    let ⟨property⟩ ← check key
    return ⟨property.getSuper⟩
  | .hasProp key base => do
    let ⟨left⟩ ← check key
    let ⟨right⟩ ← check base
    return ⟨left.hasProp right⟩
  | .chain base steps superReceiver => do
    let ⟨start⟩ ← check base
    let ⟨tail⟩ ← Chain.check steps
    return ⟨start.chain tail superReceiver⟩
  | .binary op a b => do
    let ⟨left⟩ ← check a
    let ⟨right⟩ ← check b
    return ⟨Scoped.binary op left right⟩
  | .unary op a => do
    let ⟨operand⟩ ← check a
    return ⟨Scoped.unary op operand⟩
  | .logical op a b => do
    let ⟨left⟩ ← check a
    let ⟨right⟩ ← check b
    return ⟨Scoped.logical op left right⟩
  | .seq a b => do
    let ⟨left⟩ ← check a
    let ⟨right⟩ ← check b
    return ⟨left.seq right⟩
  | .cond a b c => do
    let ⟨test⟩ ← check a
    let ⟨yes⟩ ← check b
    let ⟨no⟩ ← check c
    return ⟨Scoped.cond test yes no⟩
  | .call f es => do
    let ⟨callee⟩ ← check f
    let ⟨args⟩ ← Args.check es
    return ⟨callee.call args⟩
  | .new f es => do
    let ⟨callee⟩ ← check f
    let ⟨args⟩ ← Args.check es
    return ⟨callee.new args⟩
  | .callMethod base key es => do
    let ⟨receiver⟩ ← check base
    let ⟨property⟩ ← check key
    let ⟨args⟩ ← Args.check es
    return ⟨receiver.callMethod property args⟩
  | .callSuper key es => do
    let ⟨property⟩ ← check key
    let ⟨args⟩ ← Args.check es
    return ⟨property.callSuper args⟩
  | .delete base key => do
    let ⟨receiver⟩ ← check base
    let ⟨property⟩ ← check key
    return ⟨receiver.delete property⟩
  | .update t inc pre => do
    let ⟨target⟩ ← checkTarget t
    return ⟨Scoped.update target inc pre⟩
  | .assign t rhs => do
    let ⟨target⟩ ← checkTarget t
    let ⟨value⟩ ← check rhs
    return ⟨Scoped.assign target value⟩
  | .assignOp t op rhs => do
    let ⟨target⟩ ← checkTarget t
    let ⟨value⟩ ← check rhs
    return ⟨Scoped.assignOp target op value⟩
  | .assignLogical t op rhs => do
    let ⟨target⟩ ← checkTarget t
    let ⟨value⟩ ← check rhs
    return ⟨Scoped.assignLogical target op value⟩
  | .arr es => do
    let ⟨args⟩ ← Args.check es
    return ⟨Scoped.array args⟩
  | .obj ps => do
    let ⟨fields⟩ ← checkProps ps
    return ⟨Scoped.obj fields⟩
  | a => do
    match hit : a.literalValue? with
    | some _ => return ⟨Scoped.literal hit⟩
    | none => none

def checkTarget : (t : Target) → Option (PLift (ScopedTarget t))
  | .var x => some ⟨ScopedTarget.name x⟩
  | .frozen x => some ⟨ScopedTarget.frozen x⟩
  | .member base key => do
    let ⟨receiver⟩ ← check base
    let ⟨property⟩ ← check key
    return ⟨ScopedTarget.member receiver property⟩
  | .superMember key => do
    let ⟨property⟩ ← check key
    return ⟨ScopedTarget.superMember property⟩

def checkElements : (ms : List ClassMember) → Option (PLift (Elements ms))
  | [] => some ⟨.nil⟩
  | m :: ms => do
    let ⟨head⟩ ← checkElement m
    let ⟨tail⟩ ← checkElements ms
    return ⟨.cons head tail⟩

def checkElement : (m : ClassMember) → Option (PLift (Element m))
  | .method _ key _ | .getter _ key _ | .setter _ key _ => check key
  | .field false key _ => do
    let ⟨k⟩ ← check key
    return ⟨⟨k, by simp⟩⟩
  | .field true key init => do
    let ⟨k⟩ ← check key
    let ⟨v⟩ ← check init
    return ⟨⟨k, fun _ => v⟩⟩
  | .staticBlock _ => some ⟨trivial⟩

/-- Data property definitions evaluate keys and values in the enclosing scope.
Methods and accessors only evaluate their keys now. Their bodies capture
the free bindings and the new object as [[HomeObject]]. -/
def checkProps : (ps : List PropDef) → Option (PLift (Fields ps))
  | [] => some ⟨.nil⟩
  | .spread source _ :: ps => do
    let ⟨operand⟩ ← check source
    let ⟨rest⟩ ← checkProps ps
    return ⟨.spread operand rest⟩
  | .init key value :: ps => do
    let ⟨k⟩ ← check key
    let ⟨v⟩ ← check value
    let ⟨rest⟩ ← checkProps ps
    return ⟨.cons k v rest⟩
  | .method key _ :: ps => do
    let ⟨k⟩ ← check key
    let ⟨rest⟩ ← checkProps ps
    return ⟨.method k rest⟩
  | .getter key _ :: ps => do
    let ⟨k⟩ ← check key
    let ⟨rest⟩ ← checkProps ps
    return ⟨.getter k rest⟩
  | .setter key _ :: ps => do
    let ⟨k⟩ ← check key
    let ⟨rest⟩ ← checkProps ps
    return ⟨.setter k rest⟩
  | .proto source :: ps => do
    let ⟨operand⟩ ← check source
    let ⟨rest⟩ ← checkProps ps
    return ⟨.proto operand rest⟩

def Chain.check : (steps : List (ChainStep Expr)) → Option (PLift (Chain steps))
  | [] => some ⟨Chain.nil⟩
  | .guard :: steps => do
    let ⟨tail⟩ ← Chain.check steps
    return ⟨Chain.guard tail⟩
  | .boundary :: steps => do
    let ⟨tail⟩ ← Chain.check steps
    return ⟨Chain.boundary tail⟩
  | .get key :: steps => do
    let ⟨property⟩ ← check key
    let ⟨tail⟩ ← Chain.check steps
    return ⟨Chain.get property tail⟩
  | .call es :: steps => do
    let ⟨args⟩ ← Args.check es
    let ⟨tail⟩ ← Chain.check steps
    return ⟨Chain.call args tail⟩

def Args.check : (es : List Expr) → Option (PLift (Args es))
  | [] => some ⟨.nil⟩
  | .spreadArg source :: tail => do
    let ⟨head⟩ ← check source
    let ⟨rest⟩ ← Args.check tail
    return ⟨.cons head rest⟩
  | a :: tail => do
    if plain : a.argument.1 = false then
      let ⟨head⟩ ← check a
      let ⟨rest⟩ ← Args.check tail
      return ⟨.cons (by cases a <;> first | exact head | contradiction) rest⟩
    else none
end

-- An effectful lookup is scope-safe if the receiver and key agree.
-- A spread can run user code, but a saved await frame can expose its scope.
example (table key x : Name) :
    (Args.check [.var x, .get (.var table) (.var key), .num 4, .var x]).isSome = true := rfl

example (xs : Name) : (Args.check [.num 2, .spreadArg (.var xs)]).isSome = true := rfl

example (p : Name) : (Args.check [.num 2, .prim .awaitValue [.var p]]).isSome = false := rfl

/-- An await statement can pause before entering its expression. -/
def enters : Expr → Bool
  | .prim (.await _) _ => false
  | _ => true

theorem enterExpr (a : Expr) (h : enters a = true) (env : Env) (k : List Frame) (n : Nat) :
    (Machine.run (n+1) (.stmt env (.expr a), k) : M w Ret) =
      Machine.run n (.expr env a, .exprStmt :: k) := by
  cases a <;> try rfl
  case prim p es => cases p <;> first | rfl | contradiction

theorem ScopedStmt.expr {a : Expr} (start : enters a = true) (operand : Scoped a) :
    ScopedStmt (.expr a) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    rw [enterExpr a start, enterExpr a start]
    apply operand agree _ n
    constructor
    · intro m _
      cases m with
      | zero => rfl
      | succ m => exact ret.flow m .normal
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

mutual
def checkBinding : (p : BindingPattern) → Option (PLift (ScopedBinding p))
  | .name x => some ⟨ScopedBinding.name x⟩
  | .defaultValue p a => do
    let ⟨target⟩ ← checkBinding p
    let ⟨init⟩ ← check a
    return ⟨target.defaultValue init⟩
  | .object ps => do
    let ⟨fields⟩ ← checkProperties ps
    return ⟨ScopedBinding.object fields⟩
  | .array es none => do
    let ⟨items⟩ ← checkItems es
    return ⟨ScopedBinding.array (rest := none) items ScopedRest.close⟩
  | .array es (some p) => do
    let ⟨items⟩ ← checkItems es
    let ⟨rest⟩ ← checkBinding p
    return ⟨ScopedBinding.array (rest := some p) items (ScopedRest.collect rest)⟩

def checkProperties : (ps : List (Expr × BindingPattern)) → Option (PLift (ScopedProperties ps))
  | [] => some ⟨ScopedProperties.nil⟩
  | (key, p) :: ps => do
    let ⟨expr⟩ ← check key
    let ⟨field⟩ ← checkBinding p
    let ⟨tail⟩ ← checkProperties ps
    return ⟨ScopedProperties.cons expr field tail⟩

def checkItems : (es : List (Option BindingPattern)) → Option (PLift (ScopedElements es))
  | [] => some ⟨ScopedElements.nil⟩
  | none :: es => do
    let ⟨tail⟩ ← checkItems es
    return ⟨ScopedElements.cons (by intro p h; contradiction) tail⟩
  | some p :: es => do
    let ⟨head⟩ ← checkBinding p
    let ⟨tail⟩ ← checkItems es
    return ⟨ScopedElements.cons (by intro q h; cases h; exact head) tail⟩
end

mutual
def checkStmt : (s : Stmt) → Option (PLift (ScopedStmt s))
  | .expr a => do
    if start : enters a then
      let ⟨operand⟩ ← check a
      return ⟨ScopedStmt.expr start operand⟩
    else none
  | .bind kind p a => do
    let ⟨pattern⟩ ← checkBinding p
    let ⟨operand⟩ ← check a
    return ⟨ScopedStmt.bind kind pattern operand⟩
  | .decl kind x a => do
    let ⟨operand⟩ ← check a
    return ⟨ScopedStmt.decl kind x operand⟩
  | .varDecl x => some ⟨ScopedStmt.varDecl x⟩
  | .opaque code decls funs free action =>
    some ⟨ScopedStmt.opaqueStmt code decls funs free action⟩
  | .throw a => do
    let ⟨operand⟩ ← check a
    return ⟨ScopedStmt.throwStmt operand⟩
  | .ite a t f => do
    let ⟨test⟩ ← check a
    let ⟨yes⟩ ← checkStmt t
    let ⟨no⟩ ← checkStmt f
    return ⟨ScopedStmt.ite test yes no⟩
  | .block ss => do
    let ⟨body⟩ ← checkStmts ss
    return ⟨ScopedStmt.block body⟩
  | .loop i t u b post => do
    let ⟨init⟩ ← checkStmts i
    let ⟨test⟩ ← check t
    let ⟨update⟩ ← check u
    let ⟨body⟩ ← checkStmt b
    return ⟨loop init test update body post⟩
  | .forOf kind pattern source body => do
    let ⟨binding⟩ ← checkBinding pattern
    let ⟨src⟩ ← check source
    let ⟨step⟩ ← checkStmt body
    return ⟨ScopedStmt.forOf kind binding src step⟩
  | .tryCatch body param handler => do
    let ⟨protectedBody⟩ ← checkStmt body
    let ⟨caught⟩ ← checkStmt handler
    return ⟨ScopedStmt.tryCatch param protectedBody caught⟩
  | .tryFinally body finalizer => do
    let ⟨before⟩ ← checkStmt body
    let ⟨cleanup⟩ ← checkStmt finalizer
    return ⟨ScopedStmt.tryFinally before cleanup⟩
  | .brk => some ⟨jump .brk .brk (fun _ _ _ _ => rfl)⟩
  | .cont => some ⟨jump .cont .cont (fun _ _ _ _ => rfl)⟩
  | .breakTo label => some ⟨jump (.breakTo label) (.breakTo label) (fun _ _ _ _ => rfl)⟩
  | .continueTo label => some ⟨jump (.continueTo label) (.continueTo label) (fun _ _ _ _ => rfl)⟩
  | .breakScope body => do
    let ⟨inner⟩ ← checkStmt body
    return ⟨ScopedStmt.breakScope inner⟩
  | .labelScope label body => do
    let ⟨inner⟩ ← checkStmt body
    return ⟨ScopedStmt.labelScope label inner⟩
  | .labelContinue label body => do
    let ⟨inner⟩ ← checkStmt body
    return ⟨ScopedStmt.labelContinue label inner⟩
  | _ => none

def checkStmts : (ss : List Stmt) → Option (PLift (ScopedStmts ss))
  | [] => some ⟨ScopedStmts.nil⟩
  | s :: ss => do
    let ⟨head⟩ ← checkStmt s
    let ⟨tail⟩ ← checkStmts ss
    return ⟨ScopedStmts.cons head tail⟩
end

def supported (stmt : Stmt) : Bool := (checkStmt stmt).isSome

/-- For the statement obligation of an ordered pair of linked units. -/
theorem statement {stmt : Stmt} (agree : Agree stmt.free e e') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt (n+2) e stmt : M w Flow) = Machine.execStmt (n+2) e' stmt := by
  obtain ⟨⟨proof⟩, _⟩ := Option.isSome_iff_exists.mp (show (checkStmt stmt).isSome = true from ok)
  unfold Machine.execStmt
  exact M.bind_congr (proof agree ⟨fun _ _ => rfl, fun _ _ => rfl⟩ (n+2)) (fun _ => rfl)

end EsmSplit.Approaches.Operations.MachineScope

end
