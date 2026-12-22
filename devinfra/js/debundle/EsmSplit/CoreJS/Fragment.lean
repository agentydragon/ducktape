module

public import EsmSplit.CoreJS.Syntax

@[expose] public section

/-!
# CoreJS: the statements whose footprint is proved

Total functions on the model's syntax, which the proofs and the tools share. `Expr.allocOnly` is the shape of an
expression that only allocates ([`Frame.lean`](Frame.lean), [`Move.lean`](Move.lean)); `MayMove` says which two
statements of a bundle may run in either order (`moves_preserve`).
-/

namespace CoreJS

/-- Plain class creation stores method bodies without running them. Fields and computed keys are excluded. -/
def plainClassMembers : List ClassMember → Bool
  | [] => true
  | .method _ (.str _) _ :: ms | .getter _ (.str _) _ :: ms | .setter _ (.str _) _ :: ms =>
    plainClassMembers ms
  | _ :: _ => false

theorem plainClassMembers_fieldInits {ms : List ClassMember} (h : plainClassMembers ms = true) :
    fieldInits ms = [] := by
  induction ms with
  | nil => rfl
  | cons m ms ih =>
    cases m <;> try simp only [plainClassMembers, Bool.false_eq_true] at h
    all_goals
      rename_i static k f
      cases k <;> simp only [plainClassMembers, Bool.false_eq_true] at h
      simpa only [fieldInits] using ih h

/-- Class members whose keys do not run user code. Static blocks are excluded. -/
def literalClassMembers : List ClassMember → Bool
  | [] => true
  | .method _ (.str _) _ :: ms | .getter _ (.str _) _ :: ms | .setter _ (.str _) _ :: ms |
    .field _ (.str _) _ :: ms => literalClassMembers ms
  | _ :: _ => false

/-- Logical negation does not coerce objects to primitives. Numeric negation is safe here
only on a syntactic number literal, whose conversion cannot call user code. `void`
is included only over primitive literals, where evaluating the operand cannot
read a binding, throw, or call the host. -/
def localUnaryOperand (op : UnOp) (operand : Expr) : Bool :=
  op == .not || (op == .neg && (operand matches .num _)) ||
    (op == .void && (operand matches .undef | .null | .bool _ | .num _ | .str _))

theorem localUnaryOperand_ops {op : UnOp} {e : Expr} (h : localUnaryOperand op e = true) :
    op = .void ∨ op = .not ∨ op = .neg := by cases op <;> simp_all [localUnaryOperand]

/-- These operators on two Numbers always return a Number, including NaN and infinities. -/
def BinOp.numberArithmetic : BinOp → Bool
  | .add | .sub | .mul | .div | .mod
  | .bitAnd | .bitOr | .bitXor | .shl | .shr | .ushr => true
  | _ => false

/-- A closed arithmetic tree. Requiring Number leaves excludes coercion hooks,
binding reads and host properties such as `Math.PI`. -/
def Expr.literalArithmetic : Expr → Bool
  | .num _ => true
  | .binary op a b => op.numberArithmetic && a.literalArithmetic && b.literalArithmetic
  | _ => false

def Expr.isLiteral : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ => true
  | _ => false

/-- A primitive literal padded with `undefined` expressions to match the
evaluator depth of a member read in `PrefixProjection`. -/
def Expr.padded : Expr → Bool
  | .seq .undef b => b.isLiteral || b.padded
  | _ => false

/-- An object literal key whose evaluation reads at most one binding and
whose `ToPropertyKey` calls no user code: in the model it converts a primitive
and gives up on an object or host value. -/
def Expr.propertyKey : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ => true
  | e@(.binary ..) => e.literalArithmetic
  | e@(.seq ..) => e.padded
  | _ => false

def Expr.paddingDepth : Expr → Nat
  | .seq .undef b => b.paddingDepth + 1
  | _ => 1

theorem Expr.padded_iff {e : Expr} (h : e.padded = true) :
    ∃ b, e = .seq .undef b ∧ (b.isLiteral = true ∨ b.padded = true) := by
  unfold Expr.padded at h
  split at h
  · simp only [Bool.or_eq_true] at h
    exact ⟨_, rfl, h⟩
  · contradiction

mutual
/-- An expression that only allocates: literals, names, functions, object literals
with `propertyKey` keys, arrays, fixed-key classes with allocation-only static
initializers, and supported operators. -/
def Expr.allocOnly : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ | .host _ | .this | .func _ => true
  -- The literal allocates with the realm's intrinsic prototype. It reads no
  -- ambient constructor or prototype properties.
  | .regexp _ => true
  | e@(.binary ..) => e.literalArithmetic
  | e@(.seq ..) => e.padded
  | .unary op operand => localUnaryOperand op operand && operand.allocOnly
  | .obj props => allocOnlyProps props
  | .arr elems => allocOnlyAll elems
  | .cls _ _ _ members => allocOnlyClassMembers members
  | _ => false
def allocOnlyAll : List Expr → Bool
  | [] => true
  | e :: es => e.allocOnly && allocOnlyAll es
def allocOnlyProps : List PropDef → Bool
  | [] => true
  | .init k v :: ps => k.propertyKey && v.allocOnly && allocOnlyProps ps
  | .method (.str _) _ :: ps => allocOnlyProps ps
  | _ :: _ => false
/-- Instance initializers are deferred; static initializers run at class creation. -/
def allocOnlyClassMembers : List ClassMember → Bool
  | [] => true
  | .method _ (.str _) _ :: ms | .getter _ (.str _) _ :: ms | .setter _ (.str _) _ :: ms =>
    allocOnlyClassMembers ms
  | .field false (.str _) _ :: ms => allocOnlyClassMembers ms
  | .field true (.str _) init :: ms => init.allocOnly && allocOnlyClassMembers ms
  | _ :: _ => false
end

theorem allocOnlyClassMembers_literal {ms : List ClassMember}
    (h : allocOnlyClassMembers ms = true) : literalClassMembers ms = true := by
  induction ms with
  | nil => rfl
  | cons m ms ih =>
    cases m with
    | field static key init =>
      cases static <;> cases key <;> simp_all [allocOnlyClassMembers, literalClassMembers]
    | method static key f
    | getter static key f
    | setter static key f => cases key <;> simp_all [allocOnlyClassMembers, literalClassMembers]
    | staticBlock body => simp [allocOnlyClassMembers] at h

theorem Expr.allocOnly_of_propertyKey {k : Expr} (h : k.propertyKey = true) :
    k.allocOnly = true := by
  cases k <;> simp_all [Expr.propertyKey, Expr.allocOnly]

theorem Expr.argument_of_allocOnly {e : Expr} (h : e.allocOnly = true) :
    e.argument = (false, e) := by
  cases e <;>
    first
    | rfl
    | simp [Expr.allocOnly] at h

/-- Opaque method bodies stay deferred during plain class creation. -/
theorem allocOnly_plainClass_opaqueMethod :
    (Expr.cls (.fixed "Plain") true (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.method false (.str "method")
              (.opaque (.fixed "method") .method false 0 0 1 ["later"] .world)]).allocOnly =
      true :=
  rfl

theorem allocOnly_class_staticField_accepted :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.field true (.str "field") .undef]).allocOnly =
      true :=
  rfl

theorem allocOnly_class_staticField_effect_rejected :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.field true (.str "field") (.call (.var "effect") [])]).allocOnly =
      false :=
  rfl

theorem allocOnly_class_staticComputedField_rejected :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.field true (.var "key") .undef]).allocOnly =
      false :=
  rfl

theorem allocOnly_class_staticBlock_rejected :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.staticBlock (.opaque (.fixed "block") .arrow false 0 0 0 [] .world)]).allocOnly =
      false :=
  rfl

theorem allocOnly_class_instanceField_accepted :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.field false (.str "field") (.call (.var "sideEffect") [])]).allocOnly =
      true :=
  rfl

theorem allocOnly_class_instanceComputedField_rejected :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.field false (.var "key") .undef]).allocOnly =
      false :=
  rfl

theorem allocOnly_class_nonliteralKey_rejected :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.method false (.var "key") (.opaque (.fixed "method") .method false 0 0 1 [] .world)]).allocOnly =
      false :=
  rfl

theorem allocOnly_derivedClass_rejected :
    (Expr.derived (.fixed "Derived") false (.var "Base") [] none).allocOnly = false :=
  rfl

mutual
/-- The names an allocation-only expression reads when it runs. Functions and instance
field initializers keep bindings without reading them; static initializers run now. -/
def Expr.readsNow : Expr → List Name
  | .var x => [x]
  | .unary _ operand => operand.readsNow
  | .obj props => readsNowProps props
  | .arr elems => readsNowAll elems
  | .cls _ _ _ members => readsNowClassMembers members
  | _ => []
def readsNowAll : List Expr → List Name
  | [] => []
  | e :: es => e.readsNow ++ readsNowAll es
def readsNowProps : List PropDef → List Name
  | [] => []
  | .init k v :: ps => k.readsNow ++ v.readsNow ++ readsNowProps ps
  | _ :: ps => readsNowProps ps
def readsNowClassMembers : List ClassMember → List Name
  | [] => []
  | .field true _ init :: ms => init.readsNow ++ readsNowClassMembers ms
  | _ :: ms => readsNowClassMembers ms
end

example :
    (Expr.cls (.fixed "Plain") false (.opaque (.fixed "Plain") .classCtor false 0 0 0 [] .world)
          [.field false (.str "later") (.var "deferred"),
            .field true (.str "now") (.var "eager")]).readsNow =
      ["eager"] :=
  rfl

/-- A statement that does nothing when it runs: its work is done when the program is linked. An opaque statement that
declares only functions is one. -/
def Stmt.inert : Stmt → Bool
  | .funDecl _ | .varDecl _ | .opaque _ [] _ _ (.closures []) => true
  | _ => false

/-- Eliminate an inert statement without tying the syntactic test to a
particular evaluator or cost for entering and returning from the row. -/
theorem Stmt.inertCases {P : Stmt → Prop} {stmt : Stmt} (idle : stmt.inert = true)
    (varDecl : ∀ x, P (.varDecl x)) (funDecl : ∀ f, P (.funDecl f))
    (hoisted : ∀ code funs free, P (.opaque code [] funs free (.closures []))) : P stmt := by
  cases stmt with
  | varDecl x => exact varDecl x
  | funDecl f => exact funDecl f
  | «opaque» code decls funs free action =>
    cases decls with
    | nil =>
      cases action with
      | closures fs => cases fs with
        | nil => exact hoisted code funs free
        | cons => simp [Stmt.inert] at idle
      | world => simp [Stmt.inert] at idle
    | cons => simp [Stmt.inert] at idle
  | _ => simp [Stmt.inert] at idle

/-- A statement that only allocates and gives its own bindings their values: the names it declares and the names it
reads when it runs. A declaration whose initializer only allocates, and an opaque statement that only makes
functions, which reads none. -/
def Stmt.allocs : Stmt → Option (List Name × List Name)
  | .decl _ x e => if e.allocOnly then some ([x], e.readsNow) else none
  | .opaque _ decls funs _ (.closures _) => some (decls.map (·.1) ++ funs.map (·.1), [])
  | _ => none

/-- Two statements whose order does not matter: one does nothing when it runs, or both only allocate and neither
reads a name the other declares. -/
def mayMove (a b : Stmt) : Bool :=
  a.inert || b.inert ||
    match a.allocs, b.allocs with
    | some (xs, rs), some (ys, rs') => !rs.any ys.contains && !rs'.any xs.contains
    | _, _ => false

/-- Negating an object can invoke a user-defined conversion. -/
example : (Expr.unary .neg (.var "obj")).allocOnly = false :=
  rfl

/-- Negating a binding reads it, including when the result initializes a fresh record. -/
example :
    mayMove (.decl .const "flag" (.obj []))
        (.decl .const "record" (.obj [.init (.str "value") (.unary .not (.var "flag"))])) =
      false :=
  rfl

/-- Statements `i` and `j` of the bundle `ss` may run in either order. -/
def MayMove (ss : List Stmt) (i j : Nat) : Bool :=
  match ss[i]?, ss[j]? with
  | some a, some b => mayMove a b
  | _, _ => false

/-- `MayMove` on an array of the statements, which a tool can index in constant time. -/
def MayMoveAt (ss : Array Stmt) (i j : Nat) : Bool :=
  match ss[i]?, ss[j]? with
  | some a, some b => mayMove a b
  | _, _ => false

theorem mayMoveAt_toArray (ss : List Stmt) (i j : Nat) :
    MayMoveAt ss.toArray i j = MayMove ss i j := by simp [MayMoveAt, MayMove]

/-- Every pair that `order` runs out of the bundle's order passes `MayMove`: the last hypothesis of `moves_preserve`,
decided in time quadratic in the length of `order` (`movesOk_iff`). -/
def movesOk (ss : Array Stmt) : List Nat → Bool
  | [] => true
  | a :: l => l.all (fun b => decide (a < b) || MayMoveAt ss a b) && movesOk ss l

theorem movesOk_iff (ss : List Stmt) (order : List Nat) :
    movesOk ss.toArray order = true ↔ order.Pairwise fun a b => a < b ∨ MayMove ss a b = true := by
  induction order with
  | nil => simp [movesOk]
  | cons a l ih => simp [movesOk, List.pairwise_cons, ih, mayMoveAt_toArray]

end CoreJS

end
