module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Frame

@[expose] public section

/-!
# CoreJS: an expression that only allocates changes nothing that existed

The first footprint rule proved against the model. `Expr.allocOnly` ([`Fragment.lean`](Fragment.lean)) is the shape:
literals, names, functions, object literals with named data properties, array literals, and fixed-key classes with allocation-only static fields. `allocOnly_extends`: however such an expression ends, every
object and every binding that existed before is unchanged, and nothing is printed. What it made is new.
-/

namespace CoreJS

variable {W : World}

/-- Literal class keys cannot observe the surrounding state. -/
theorem evalExpr_str_inert (n : Nat) (env : Env) (key : JSString) :
    Inert (evalExpr n env (.str key) : M W Val) := by
  cases n <;> intro s
  · trivial
  · rfl

theorem evalMembers_plain_keeps (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : plainClassMembers ms = true) {base s : State W} (hb : Extends base s)
    (hp : base.objAt proto = none) (hc : base.objAt c = none) :
    (evalMembers n env proto c ms s).Keeps base := by
  induction n generalizing ms s with
  | zero =>
    unfold evalMembers; trivial
  | succ n ih =>
    cases ms with
    | nil => exact (inert_pure _).keeps hb
    | cons m ms =>
      cases m <;> try simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        rename_i static k f
        cases k <;> simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        unfold evalMembers
        refine keeps_bind ((evalExpr_str_inert n env _).keeps hb) fun key s1 _ hb1 => ?_
        refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
        refine keeps_bind (makeClassMethod_keeps env _ name _ f hb2) fun value s3 _ hb3 => ?_
        refine keeps_bind (defineOwn_keeps _ name _ hb3 ?_) fun _ s4 _ hb4 => ?_
        · cases static <;> assumption
        · refine keeps_bind ((inert_pure _).keeps hb4) fun field s5 _ hb5 => ?_
          exact keeps_bind (ih ms h hb5) fun _ s6 _ hb6 => (inert_pure _).keeps hb6

theorem evalMembers_literal_keeps (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : literalClassMembers ms = true) {base s : State W} (hb : Extends base s)
    (hp : base.objAt proto = none) (hc : base.objAt c = none) :
    (evalMembers n env proto c ms s).Keeps base := by
  induction n generalizing ms s with
  | zero =>
    unfold evalMembers; trivial
  | succ n ih =>
    cases ms with
    | nil => exact (inert_pure _).keeps hb
    | cons m ms =>
      cases m with
      | field static k
        init =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine keeps_bind ((evalExpr_str_inert n env _).keeps hb) fun _ s1 _ hb1 => ?_
        refine keeps_bind ((inert_lift _).keeps hb1) fun _ s2 _ hb2 => ?_
        refine keeps_bind ((inert_pure _).keeps hb2) fun _ s3 _ hb3 => ?_
        exact keeps_bind (ih ms h hb3) fun _ s4 _ hb4 => (inert_pure _).keeps hb4
      | method static k f
      | getter static k f
      | setter static k
        f =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine keeps_bind ((evalExpr_str_inert n env _).keeps hb) fun _ s1 _ hb1 => ?_
        refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
        refine keeps_bind (makeClassMethod_keeps env _ name _ f hb2) fun _ s3 _ hb3 => ?_
        refine keeps_bind (defineOwn_keeps _ name _ hb3 ?_) fun _ s4 _ hb4 => ?_
        · cases static <;> assumption
        · refine keeps_bind ((inert_pure _).keeps hb4) fun _ s5 _ hb5 => ?_
          exact keeps_bind (ih ms h hb5) fun _ s6 _ hb6 => (inert_pure _).keeps hb6
      | staticBlock _ => simp [literalClassMembers] at h

theorem evalStaticInitializers_keeps (n : Nat) (env : Env) (target : Addr)
    (ih :
      ∀ env e (base s : State W),
        e.allocOnly = true → Extends base s → (evalExpr n env e s).Keeps base)
    (plan : List (Option PropertyKey × Expr)) (h : ∀ step ∈ plan, step.2.allocOnly = true)
    {base s : State W} (hb : Extends base s) (ha : base.objAt target = none) :
    (evalStaticInitializers (evalExpr n env) target plan s).Keeps base := by
  induction plan generalizing s with
  | nil => exact (inert_pure _).keeps hb
  | cons step rest ihPlan =>
    obtain ⟨key, init⟩ := step
    unfold evalStaticInitializers
    refine keeps_bind (ih env init base s (h (key, init) (by simp)) hb) fun value s1 _ hb1 => ?_
    refine keeps_bind ?_ fun _ s2 _ hb2 => ihPlan (fun step hs => h step (by simp [hs])) hb2
    cases key with
    | none => exact (inert_pure _).keeps hb1
    | some key => exact defineOwn_keeps target key _ hb1 ha

/-- With fixed prototype parents, an anonymous class with plain members preserves the existing state. -/
theorem finishDerived_plain_keeps (n : Nat) (env : Env) (name : DisplayName) (members : List ClassMember)
    (parents : Addr × Option Addr) (h : plainClassMembers members = true) {base s : State W}
    (hb : Extends base s) :
    ((finishDerived (evalMembers n) env name false members parents none) s).Keeps base := by
  unfold finishDerived finishDerivedMembers
  simp only [plainClassMembers_fieldInits h, List.zip_nil_right, List.filterMap_nil,
    List.isEmpty_nil]
  refine keeps_bind (alloc_keeps _ hb) fun proto s1 h1 hb1 => ?_
  have hp : base.objAt proto = none := hb.fresh (alloc_ok h1).1
  refine keeps_bind (alloc_keeps _ hb1) fun c s2 h2 hb2 => ?_
  have hc : base.objAt c = none := hb1.fresh (alloc_ok h2).1
  refine keeps_bind (initializeObj_keeps proto _ hb2 hp) fun _ s3 _ hb3 => ?_
  refine keeps_bind (evalMembers_plain_keeps n env proto c members h hb3 hp hc) fun _ s4 _ hb4 => ?_
  exact keeps_bind ((inert_pure ()).keeps hb4) fun _ s5 _ hb5 => (inert_pure _).keeps hb5

/-! ## The shape, and the theorem -/

/-- Both admitted unary operations return a value determined by the operand alone. -/
theorem evalExpr_localUnary {W : World} {op : UnOp} {operand : Expr}
    (h : localUnaryOperand op operand = true) (n : Nat) (env : Env) :
    evalExpr (W := W) (n + 1) env (.unary op operand) =
      (evalExpr n env operand >>= fun v => lift (unop (initialState W 0 []) op v)) := by
  rcases localUnaryOperand_ops h with h | h | h <;> cases h <;> rfl

/-- At any fuel, a literal arithmetic tree either runs out of fuel or returns
a Number independent of the state. Use the evaluator's own binary operation,
so the move proof does not fold constants or approximate IEEE arithmetic. -/
theorem evalExpr_literalArithmetic (fuel : Nat) (env : Env) (e : Expr)
    (h : e.literalArithmetic = true) :
    (evalExpr fuel env e : M W Val) = outOfFuel ∨
      ∃ x : Float, evalExpr (W := W) fuel env e = pure (.num x) := by
  induction fuel generalizing e with
  | zero => exact Or.inl rfl
  | succ n
    ih =>
    cases e <;> simp only [Expr.literalArithmetic, Bool.false_eq_true, Bool.and_eq_true] at h
    case num x => exact Or.inr ⟨x, rfl⟩
    case binary op a b =>
      obtain ⟨⟨hop, ha⟩, hb⟩ := h
      rw [evalExpr]
      rcases ih a ha with hf | ⟨x, hx⟩
      · rw [hf]; exact Or.inl rfl
      rw [hx]
      rcases ih b hb with hf | ⟨y, hy⟩
      · rw [hf]; exact Or.inl rfl
      rw [hy]
      cases op <;>
        first
        | contradiction
        | exact Or.inr ⟨_, rfl⟩

/-- A padded literal runs out of fuel below its depth and otherwise returns
the literal value without reading or changing state. -/
theorem evalExpr_padded (fuel : Nat) (env : Env) (e : Expr) (h : e.padded = true) :
    fuel < e.paddingDepth ∧ (evalExpr fuel env e : M W Val) = outOfFuel ∨
      ∃ v, evalExpr (W := W) fuel env e = pure v := by
  induction fuel generalizing e with
  | zero =>
    obtain ⟨b, rfl, _⟩ := Expr.padded_iff h
    exact Or.inl ⟨Nat.zero_lt_succ _, rfl⟩
  | succ n ih =>
    obtain ⟨b, rfl, hb⟩ := Expr.padded_iff h
    cases n with
    | zero =>
      have pos : 0 < b.paddingDepth := by
        unfold Expr.paddingDepth
        split <;> omega
      exact Or.inl ⟨Nat.succ_lt_succ pos, rfl⟩
    | succ n =>
      rcases hb with lit | padded
      · cases b <;> simp only [Expr.isLiteral, Bool.false_eq_true] at lit <;> exact Or.inr ⟨_, rfl⟩
      · have evalPad : (evalExpr (n + 2) env (.seq .undef b) : M W Val) =
            evalExpr (n + 1) env b := rfl
        rw [evalPad]
        rcases ih b padded with ⟨small, run⟩ | done
        · exact Or.inl ⟨Nat.succ_lt_succ small, run⟩
        · exact Or.inr done

theorem allocOnly_keeps (n : Nat) :
    (∀ env e (base s : State W),
        e.allocOnly = true → Extends base s → (evalExpr n env e s).Keeps base) ∧
      (∀ env es (base s : State W),
        allocOnlyAll es = true → Extends base s → (evalArgs n env es s).Keeps base) ∧
      (∀ env a ps (base s : State W),
        allocOnlyProps ps = true →
          Extends base s → base.objAt a = none → (evalProps n env a ps s).Keeps base) := by
  induction n with
  | zero =>
    refine
      ⟨fun env e base s _ _ => ?_, fun env es base s _ _ => ?_, fun env a ps base s _ _ _ => ?_⟩
    · unfold evalExpr; trivial
    · unfold evalArgs; trivial
    · unfold evalProps; trivial
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine
      ⟨fun env e base s he hb => ?_, fun env es base s he hb => ?_, fun env a ps base s he hb ha =>
        ?_⟩
    · cases e <;> try simp only [Expr.allocOnly, Bool.false_eq_true] at he
      all_goals try unfold evalExpr
      case undef | null | bool | num | str | host | this => exact (inert_pure _).keeps hb
      case regexp data =>
        exact
          keeps_bind (alloc_keeps (regexpObject data) hb) fun a _ _ h =>
            (inert_pure (Val.obj a)).keeps h
      case binary op a b =>
        change (evalExpr (n + 1) env (.binary op a b) s).Keeps base
        rcases evalExpr_literalArithmetic (W := W) (n + 1) env _ he with hf | ⟨x, hx⟩
        · rw [hf]; trivial
        · rw [hx]; exact (inert_pure _).keeps hb
      case seq a b =>
        change (evalExpr (n + 1) env (.seq a b) s).Keeps base
        rcases evalExpr_padded (W := W) (n + 1) env _ he with ⟨_, hf⟩ | ⟨_, hv⟩
        · rw [hf]; trivial
        · rw [hv]; exact (inert_pure _).keeps hb
      case var x => exact readVar_keeps env x hb
      case unary op operand =>
        simp only [Bool.and_eq_true] at he
        obtain ⟨hop, ha⟩ := he
        change (evalExpr (n + 1) env (.unary op operand) s).Keeps base
        rw [evalExpr_localUnary hop]
        exact keeps_bind (ihE env operand base s ha hb) fun _ _ _ h => (inert_lift _).keeps h
      case func f => exact makeFunc_keeps env f hb
      case obj props =>
        refine keeps_bind (alloc_keeps _ hb) fun a s1 h1 hb1 => ?_
        refine
          keeps_bind (ihP env a props base s1 he hb1 (hb.fresh (alloc_ok h1).1)) fun _ s2 _ hb2 =>
            ?_
        exact (inert_pure _).keeps hb2
      case cls name self ctor
        members =>
        refine keeps_bind (selfScope_keeps env self name.spelling hb) fun env1 s1 h1 hb1 => ?_
        refine keeps_bind (alloc_keeps _ hb1) fun proto s2 h2 hb2 => ?_
        have hp : base.objAt proto = none := hb1.fresh (alloc_ok h2).1
        refine keeps_bind (alloc_keeps _ hb2) fun c s3 h3 hb3 => ?_
        have hc : base.objAt c = none := hb2.fresh (alloc_ok h3).1
        refine keeps_bind (initializeObj_keeps proto _ hb3 hp) fun _ s4 _ hb4 => ?_
        refine
          keeps_bind
            (evalMembers_literal_keeps n env1 proto c members (allocOnlyClassMembers_literal he) hb4
              hp hc)
            fun keys s5 _ hb5 => ?_
        refine keeps_bind (modifyObj_keeps c _ hb5 hc) fun _ s6 _ hb6 => ?_
        refine keeps_bind (initSelf_keeps _ h1 hb hb6) fun _ s7 _ hb7 => ?_
        refine
          keeps_bind
            (evalStaticInitializers_keeps n _ c ihE _
              (fun _ hs => (staticInitializers_allocOnly he keys hs).1) hb7 hc)
            fun _ s8 _ hb8 => ?_
        exact (inert_pure _).keeps hb8
      case arr elems =>
        refine keeps_bind (ihA env elems base s he hb) fun vs s1 _ hb1 => ?_
        refine keeps_bind (alloc_keeps _ hb1) fun a s2 _ hb2 => ?_
        exact (inert_pure _).keeps hb2
    · cases es with
      | nil =>
        unfold evalArgs; exact (inert_pure _).keeps hb
      | cons e es =>
        simp only [allocOnlyAll, Bool.and_eq_true] at he
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        refine keeps_bind (ihE env e base s he.1 hb) fun v s1 _ hb1 => ?_
        change ((evalArgs n env es >>= fun rest => pure ([v] ++ rest)) s1).Keeps base
        refine keeps_bind (ihA env es base s1 he.2 hb1) fun vs s2 _ hb2 => ?_
        exact (inert_pure _).keeps hb2
    · cases ps with
      | nil =>
        unfold evalProps; exact (inert_pure _).keeps hb
      | cons p ps =>
        cases p with
        | init k
          v =>
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          unfold evalProps
          refine keeps_bind (ihE env k base s (Expr.allocOnly_of_propertyKey he.1.1) hb)
            fun kv s1 _ hb1 => ?_
          refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
          refine keeps_bind (ihE env v base s2 he.1.2 hb2) fun vv s3 _ hb3 => ?_
          exact
            keeps_bind (defineOwn_keeps a name _ hb3 ha) fun _ s4 _ hb4 =>
              ihP env a ps base s4 he.2 hb4 ha
        | method k f =>
          cases k <;> simp only [allocOnlyProps, Bool.false_eq_true] at he
          rename_i key
          unfold evalProps
          refine keeps_bind (ihE env (.str key) base s rfl hb) fun _ s1 _ hb1 => ?_
          refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
          refine keeps_bind (makeClassMethod_keeps env a name "" f hb2) fun _ s3 _ hb3 => ?_
          exact
            keeps_bind (defineOwn_keeps a name _ hb3 ha) fun _ s4 _ hb4 =>
              ihP env a ps base s4 he hb4 ha
        | getter
        | setter
        | proto
        | spread => simp only [allocOnlyProps, Bool.false_eq_true] at he

/-- **An expression that only allocates changes nothing that existed**, however it ends: with a value, with a throw
(a name in its dead zone), or out of fuel. Every object and binding of `s` is in the final state unchanged, and the
output is the same. -/
theorem allocOnly_extends {e : Expr} (h : e.allocOnly = true) (fuel : Nat) (env : Env)
    (s : State W) : (evalExpr fuel env e s).Keeps s :=
  (allocOnly_keeps fuel).1 env e s s h (Extends.refl s)

/-- **A declaration whose initializer only allocates** leaves every object that existed as it was, prints nothing, and
changes no binding but the one of its name. This is the footprint "binds `x`, no effect" for such a unit. -/
theorem decl_allocOnly {e : Expr} (h : e.allocOnly = true) (fuel : Nat) (env : Env)
    (kind : DeclKind) (x : Name) (s : State W) :
    (execStmt fuel env (.decl kind x e) s).KeepsBut (env.vars.lookup x) s := by
  cases fuel with
  | zero =>
    unfold execStmt; trivial
  | succ n =>
    cases kind <;> unfold execStmt
    case var =>
      refine keeps_bind_but (allocOnly_extends h n env s) fun v s1 hb1 => ?_
      exact keepsBut_bind_inert (writeVar_keepsBut env x v hb1) fun _ => inert_pure _
    all_goals
      refine keeps_bind_but (allocOnly_extends h n env s) fun v s1 hb1 => ?_
      exact keepsBut_bind_inert (initVar_keepsBut env x v hb1) fun _ => inert_pure _

end CoreJS

end
