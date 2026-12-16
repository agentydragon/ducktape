module

public import Operations.OrderedGlobalRead
public import EsmSplit.CoreJS.MachineCompose

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine
open OrderedGlobalRead (Returns Immediate resumeRead initializeDecl)

variable {w : World} {e e' : Env} {k l : List Frame} {a b : Expr}

/-- A subexpression may save either environment on the stack. It has to
deliver the same outcome to any two continuations agreeing on values and
throws. This is exact at each step bound, including exhaustion. A pause
can expose the saved frames themselves, so this law needs a separate
argument for any expression that can suspend its current activation. -/
def Scoped (a : Expr) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree a.free e e' → ∀ {k l : List Frame}, Returns w k l →
    ∀ n, (Machine.run true n (.expr e a, k) : M w Ret) = Machine.run true n (.expr e' a, l)

/-- For recursive continuations (e.g. another loop iteration), compare
only the runs that fit in the remaining budget. -/
def ScopedAt (a : Expr) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree a.free e e' → ∀ {k l : List Frame} (n : Nat),
    (∀ m ≤ n, ∀ v, (Machine.run true m (.ret (.val v), k) : M w Ret) =
      Machine.run true m (.ret (.val v), l)) →
    (∀ m ≤ n, ∀ v, (Machine.run true m (.raise v, k) : M w Ret) =
      Machine.run true m (.raise v, l)) →
    (Machine.run true n (.expr e a, k) : M w Ret) = Machine.run true n (.expr e' a, l)

-- The same prefix argument works for both kinds of completion. A
-- statement can deliver any Flow (including a labelled jump), whereas
-- an expression can deliver only a value. Both can raise an exception.
inductive ResultKind : {α : Type} → (α → Ret) → Prop where
  | value : ResultKind Ret.val
  | flow : ResultKind Ret.flow

variable {α : Type} {pack : α → Ret}

private def Stable (pack : α → Ret) (c : Config) (s : State w) (n : Nat) : Prop :=
  ∀ {i j : List Frame},
    (∀ m x, (Machine.run true m (.ret (pack x), i) : M w Ret) = Machine.run true m (.ret (pack x), j)) →
    (∀ m v, (Machine.run true m (.raise v, i) : M w Ret) = Machine.run true m (.raise v, j)) →
    Machine.run true n (c.under i) s = Machine.run true n (c.under j) s

private theorem pause_under {c : Config} (hc : c.finished? = (none : Option (M w Ret))) (i : List Frame) :
    (c.under i).pause? (W := w) = (c.pause? (W := w)).map fun (read, fs) => (read, fs ++ i) := by
  obtain ⟨ctrl, p⟩ := c
  cases ctrl <;> try rfl
  case ret r =>
    cases p with
    | nil => contradiction
    | cons f tail =>
      cases r <;> try rfl
      case vals vs =>
        match vs with
        | [] | _ :: _ :: _ => rfl
        | [_] =>
          cases f <;> try rfl
          case primArgs op => cases op <;> rfl
  case stmt env st =>
    cases st <;> try rfl
    case expr a =>
      cases a <;> try rfl
      case prim op args =>
        cases op <;> try rfl
        case await target =>
          match args with
          | [] => rfl
          | x :: xs =>
            cases x <;> try rfl
            case var => cases xs <;> cases target <;> rfl

private theorem Stable.probes {c : Config} {s : State w} {n : Nat}
    (same : Stable pack c s n) (kind : ResultKind pack) :
    Machine.run true n (c.under [.unitNormal]) s = Machine.run true n (c.under [.argTail []]) s :=
  same (fun m _ => by cases kind <;> cases m <;> rfl) (fun m _ => by cases m <;> rfl)

private theorem paused_mismatch (v : Val) (fs : List Frame) (f : Frame) (n : Nat) :
    (Machine.run true (n+1) (.ret (.paused v fs), f :: k) : M w Ret) = mismatch := by
  cases f <;> rfl

-- One tick distinguishes an empty stack from any nonempty stack:
-- step guards throws, so unwinding a frame cannot finish in that tick.
private theorem nonempty (f : Frame) (s : State w) :
    Machine.run true 1 (.raise .undef, f :: k) s ≠ .throw .undef s := by
  change (step (hooks 0 true) (.raise .undef, f :: k) >>= Machine.run true 0) s ≠ _
  rw [M.bind_apply]
  cases h : step (hooks 0 true) (.raise .undef, f :: k) s <;> try (intro eq; cases eq)
  exact absurd h (step_noThrow _ _ _ _ _)

-- A frame expecting a different kind of result rejects every legal
-- return and propagates every throw. Such frames distinguish internal
-- results that must not escape to the caller.
private theorem Stable.result {s : State w} {n : Nat} {r : Ret}
    (same : Stable pack (.ret r, []) s (n+1)) (kind : ResultKind pack)
    (result : ∀ m ≤ n+1, ∀ x, (Machine.run true m (.ret (pack x), k) : M w Ret) =
      Machine.run true m (.ret (pack x), l))
    (raised : (Machine.run true 1 (.raise .undef, k) : M w Ret) = Machine.run true 1 (.raise .undef, l)) :
    Machine.run true (n+1) (.ret r, k) s = Machine.run true (n+1) (.ret r, l) s := by
  cases r with
  | val v =>
    cases kind with
    | value => exact congrFun (result _ (Nat.le_refl _) v) s
    | flow =>
      have h := same (i := [.exprStmt]) (j := [.unitNormal])
        (fun m _ => by cases m <;> rfl) (fun m _ => by cases m <;> rfl)
      cases n <;> cases h
  | flow f =>
    cases kind with
    | flow => exact congrFun (result _ (Nat.le_refl _) f) s
    | value =>
      have h := same (i := [.breakScope]) (j := [.unitNormal])
        (fun m _ => by cases m <;> rfl) (fun m _ => by cases m <;> rfl)
      cases f <;> cases n <;> cases h
  | unit =>
    have h := same.probes kind
    cases n <;> cases h
  | vals vs =>
    have h := same.probes kind
    match vs with
    | [] | [_] | _ :: _ :: _ => cases n <;> cases h
  | keys _ =>
    have h := same (i := [.membersCons none]) (j := [.unitNormal])
      (fun m _ => by cases kind <;> cases m <;> rfl) (fun m _ => by cases m <;> rfl)
    cases n <;> cases h
  | ref _ =>
    -- An assignment with RHS `await undefined` suspends before using
    -- the reference; a shorter run exhausts fuel before that pause.
    have h := same (i := [.assignTarget ⟨[], .undef, none⟩ (.prim .awaitValue [.undef])])
      (j := [.unitNormal]) (fun m _ => by cases kind <;> cases m <;> rfl) (fun m _ => by cases m <;> rfl)
    match n with
    | 0 | 1 | 2 | 3 | 4 | 5 | 6 | _+7 => cases h
  | paused v fs =>
    have h := congrFun raised s
    cases k <;> cases l
    · rfl
    · exact absurd h.symm (nonempty _ s)
    · exact absurd h (nonempty _ s)
    · rw [paused_mismatch, paused_mismatch]

-- Follow the common prefix of the two runs, including its state changes.
-- Only a finished prefix can transfer control to the caller.
private theorem Stable.truncate {c : Config} {s : State w} {n : Nat} (same : Stable pack c s n)
    (kind : ResultKind pack)
    (result : ∀ m ≤ n, ∀ x, (Machine.run true m (.ret (pack x), k) : M w Ret) =
      Machine.run true m (.ret (pack x), l))
    (raised : ∀ m ≤ n, ∀ v, (Machine.run true m (.raise v, k) : M w Ret) =
      Machine.run true m (.raise v, l)) :
    Machine.run true n (c.under k) s = Machine.run true n (c.under l) s := by
  induction n generalizing c s with
  | zero => rfl
  | succ n ih =>
    cases hc : c.finished? (W := w) with
    | some r =>
      obtain ⟨o, _, he⟩ := attempt_run_finished hc n []
      simp only [Config.under, List.append_nil] at he
      change c = Outcome.over o [] at he
      subst c
      cases o with
      | error v => exact congrFun (raised _ (Nat.le_refl _) v) s
      | ok r => exact Stable.result same kind result (raised 1 (Nat.succ_pos n) .undef)
    | none =>
      cases hp : c.pause? (W := w) with
      | some p =>
        obtain ⟨read, fs⟩ := p
        -- A successful Await (#sec-await) saves the entire stack, which
        -- would distinguish even stacks agreeing on all completions.
        have pause (i : List Frame) : Machine.run true (n+1) (c.under i) s =
            ((fun v => Ret.paused v (fs ++ i)) <$> read) s := by
          rw [Machine.run]
          unfold Config.stop?
          rw [Config.finished?_under hc, pause_under hc, hp]
          rfl
        have h := same.probes kind
        simp only [pause, map_eq_pure_bind, M.bind_apply] at h ⊢
        cases e : read s <;> try rfl
        simp [e, Pure.pure] at h
      | none =>
        have advance (i : List Frame) : Machine.run true (n+1) (c.under i) s =
            (step (hooks n true) c >>= fun d => Machine.run true n (d.under i)) s := by
          rw [Machine.run]
          unfold Config.stop?
          rw [Config.finished?_under hc, pause_under hc, hp]
          change (step (hooks n true) (c.under i) >>= Machine.run true n) s = _
          rw [step_under _ _ _ hc, map_eq_pure_bind, bind_assoc]
          simp only [pure_bind]
        simp only [advance, M.bind_apply]
        cases e : step (hooks n true) c s <;> try rfl
        apply ih _ (fun m hm => result m (Nat.le.step hm)) (fun m hm => raised m (Nat.le.step hm))
        intro i j ret err
        simpa only [advance, M.bind_apply, e] using same ret err

/-- A continuation waiting below a scope-safe control only needs to
agree at bounds still reachable from the control's starting bound. -/
theorem ResultKind.bounded (kind : ResultKind pack) (c : Control) (n : Nat)
    (same : ∀ {i j : List Frame},
      (∀ m x, (Machine.run true m (.ret (pack x), i) : M w Ret) = Machine.run true m (.ret (pack x), j)) →
      (∀ m v, (Machine.run true m (.raise v, i) : M w Ret) = Machine.run true m (.raise v, j)) →
      (Machine.run true n (c, i) : M w Ret) = Machine.run true n (c, j))
    (result : ∀ m ≤ n, ∀ x, (Machine.run true m (.ret (pack x), k) : M w Ret) =
      Machine.run true m (.ret (pack x), l))
    (raised : ∀ m ≤ n, ∀ v, (Machine.run true m (.raise v, k) : M w Ret) =
      Machine.run true m (.raise v, l)) :
    (Machine.run true n (c, k) : M w Ret) = Machine.run true n (c, l) := by
  funext s
  apply Stable.truncate (c := (c, [])) _ kind result raised
  intro i j ret err
  exact congrFun (same ret err) s

/-- Every scope certificate, including the checker's, works with a
continuation induction hypothesis restricted to the current bound. -/
theorem Scoped.bounded {a : Expr} (scope : Scoped a) : ScopedAt a := by
  intro w e e' agree k l n value raised
  refine (scope agree (k := k) (l := k) ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n).trans ?_
  apply ResultKind.value.bounded (.expr e' a) n _ value raised
  intro i j ret err
  exact scope (e := e') (e' := e') ⟨rfl, rfl, fun _ _ => rfl⟩ ⟨ret, err⟩ n

/-- [RegExpCreate](https://tc39.es/ecma262/#sec-regexpcreate) for a
validated literal: allocate a fresh object in the current region with
`lastIndex` zero. Neither allocation nor its failure reads the scope. -/
theorem Scoped.regexp (data : RegExpData) : Scoped (.regexp data) := by
  intro w e e' _ k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    funext s
    simp only [Machine.run, Config.stop?, Config.finished?, Config.pause?, step, enter,
      map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases alloc (W := w) (regexpObject data) s with
    | ok a t => exact congrFun (ret.value n (.obj a)) t
    | throw v t => exact congrFun (ret.raised n v) t
    | _ => rfl

def evaluate (n : Nat) (env : Env) (a : Expr) : M w Val :=
  Machine.run true n (.expr env a, []) >>= Ret.val?

def hooks (w : World) (n : Nat) : Hooks w :=
  { call := Machine.call true n, construct := Machine.construct true n,
    converse := Machine.converse true n, expr := evaluate n, fuel := n }

def advance (k : List Frame) (n : Nat) (m : M w Next) : M w Ret :=
  Next.over k <$> guarded m >>= Machine.run true n

/-- Only a normal result advances to the rest of the step.
Unwind with the actual post-effect state. -/
theorem advanceBind {α : Type} {a b : M w α} {f g : α → M w Next} {n : Nat}
    (raised : ∀ v, (Machine.run true n (.raise v, k) : M w Ret) = Machine.run true n (.raise v, l))
    (same : a = b) (next : ∀ x, advance k n (f x) = advance l n (g x)) :
    advance k n (a >>= f) = advance l n (b >>= g) := by
  subst b
  funext s
  simp only [advance, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases a s with
  | ok x t => exact congrFun (next x) t
  | throw v t => exact congrFun (raised v) t
  | _ => rfl

/-- A value-consuming frame whose effect is independent of the saved
environment. The effect may run user code; unwinding bypasses it. -/
theorem effect (ret : Returns w k l) (frame : Frame) (action : Nat → Val → M w Val)
    (value : ∀ stack n v,
      (Machine.run true (n+1) (.ret (.val v), frame :: stack) : M w Ret) =
        (Next.over stack <$> guarded (do give (.val (← action n v))) >>= Machine.run true n))
    (raised : ∀ stack n v,
      (Machine.run true (n+1) (.raise v, frame :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack)) :
    Returns w (frame :: k) (frame :: l) := by
  constructor
  · intro n v
    cases n with
    | zero => rfl
    | succ n =>
      rw [value, value]
      exact resumeRead (action n v) k l n (ret.value n) (ret.raised n)
  · intro n v
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, ret.raised]

/-- The second operand runs with the first value saved in the frame.
An exception from the first operand skips the second operand altogether. -/
theorem operands (left : Scoped a) (right : Scoped b)
    (agree : Agree (a.free ++ b.free) e e') (ret : Returns w k l)
    (first : Env → Frame) (second : Val → Frame)
    (next : ∀ v, Returns w (second v :: k) (second v :: l))
    (value : ∀ env stack n v,
      (Machine.run true (n+1) (.ret (.val v), first env :: stack) : M w Ret) =
        Machine.run true n (.expr env b, second v :: stack))
    (raised : ∀ env stack n v,
      (Machine.run true (n+1) (.raise v, first env :: stack) : M w Ret) =
        Machine.run true n (.raise v, stack)) (n : Nat) :
    (Machine.run true n (.expr e a, first e :: k) : M w Ret) =
      Machine.run true n (.expr e' a, first e' :: l) := by
  apply left (agree.mono fun x hx => List.mem_append_left _ hx) _ n
  constructor
  · intro m v
    cases m with
    | zero => rfl
    | succ m =>
      rw [value, value]
      exact right (agree.mono fun x hx => List.mem_append_right _ hx) (next v) m
  · intro m v
    cases m with
    | zero => rfl
    | succ m => rw [raised, raised, ret.raised]

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) on a computed property.
The actual base is the receiver, even when the descriptor is inherited. -/
theorem Scoped.get (base : Scoped a) (key : Scoped b) : Scoped (.get a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands base key agree ret (fun env => .getBase env b) Frame.getKey ?_
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro receiver
    exact effect ret _ (fun m v => getProp (Machine.call true m) receiver v)
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- Evaluate both operands left to right, then let the machine perform
the operator, including any user code reached during coercion. -/
theorem Scoped.binary (op : BinOp) (left : Scoped a) (right : Scoped b) :
    Scoped (.binary op a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands left right agree ret (fun env => .binaryLeft env op b) (Frame.binaryRight op) ?_
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro x
    exact effect ret _ (fun m v => applyBinary (Machine.call true m) op x v)
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)

/-- [The in Operator](https://tc39.es/ecma262/#sec-relational-operators-runtime-semantics-evaluation)
evaluates the key expression before the base. CoreJS performs its modeled
ToPropertyKey and HasProperty only after both operands return. -/
theorem Scoped.hasProp (key : Scoped a) (base : Scoped b) : Scoped (.hasProp a b) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine operands key base agree ret (fun env => .hasKey env b) Frame.hasBase ?_
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl) n
    intro name
    exact effect ret _ (fun _ v => CoreJS.hasProp name v)
      (fun _ _ _ => rfl) (fun _ _ _ => rfl)

end EsmSplit.Approaches.Operations.MachineScope

end
