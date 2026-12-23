module

public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.Machine.MachineExpression

@[expose] public section

namespace CoreJS.Machine

variable {w u : World} {s : State w} {env : Env} {e a b : Expr}

namespace ExactEval

variable {t z : State w} {i j : Nat} {x v : Val}

/-- Enter the test and resume its frame. The next control is either the
selected operand or the value already returned by a short circuit. -/
private theorem branch (test : ExactEval s env a i x t) (frame : Frame) (next : Control)
    (enter : ∀ k n, run (n+1) (.expr env e, k) s = run n (.expr env a, frame :: k) s)
    (select : ∀ k n, run (n+1) (.ret (.val x), frame :: k) t = run n (next, k) t)
    (done : ∀ k n, run (n+j) (next, k) t = run n (.ret (.val v), k) z)
    (short : ∀ k n, n < j → run n (next, k) t = .fuel) :
    ExactEval s env e (i + j + 2) v z := by
  constructor
  · intro k n
    rw [show n + (i + j + 2) = n + j + 1 + i + 1 by omega, enter, test.done, select, done]
  · intro k n lt
    cases n with
    | zero => rfl
    | succ n =>
      rw [enter]
      by_cases low : n < i
      · exact test.short _ _ low
      rw [show n = n - i + i by omega, test.done]
      generalize h : n - i = rest
      cases rest with
      | zero => rfl
      | succ m => rw [select]; exact short _ _ (by omega)

theorem conditional {yes no : Expr} {chosen : Bool} (test : ExactEval s env a i x t)
    (truth : toBoolean x w.hostObject = .ok chosen)
    (arm : ExactEval t env (if chosen then yes else no) j v z) :
    ExactEval s env (.cond a yes no) (i + j + 2) v z := by
  refine test.branch (.condTest env yes no) (.expr env (if chosen then yes else no))
    (fun _ _ => rfl) ?_ arm.done arm.short
  intro k n
  change ((Next.over k <$> guarded (do
    if ← lift (toBoolean x w.hostObject) then pure (.expr env yes, []) else pure (.expr env no, []))) >>=
    run n) t = _
  rw [truth]
  cases chosen <;> rfl

private theorem resumeLogical {op : LogOp} {stop : Bool}
    (hit : shortCircuits op x w.hostObject = .ok stop) (env : Env) (b : Expr) (k : List Frame) (n : Nat) :
    run (n+1) (.ret (.val x), .logicalLeft env op b :: k) t =
      run n ((if stop then .ret (.val x) else .expr env b), k) t := by
  change ((Next.over k <$> guarded (do
    if ← lift (shortCircuits op x w.hostObject) then give (.val x) else pure (.expr env b, []))) >>=
    run n) t = _
  rw [hit]
  cases stop <;> rfl

theorem logicalStop {op : LogOp} (left : ExactEval s env a i x t)
    (hit : shortCircuits op x w.hostObject = .ok true) (b : Expr) :
    ExactEval s env (.logical op a b) (i + 2) x t :=
  left.branch (j := 0) (.logicalLeft env op b) (.ret (.val x)) (fun _ _ => rfl)
    (resumeLogical hit env b) (fun _ _ => rfl) (fun _ _ h => (Nat.not_lt_zero _ h).elim)

theorem logicalRight {op : LogOp} (left : ExactEval s env a i x t)
    (hit : shortCircuits op x w.hostObject = .ok false) (right : ExactEval t env b j v z) :
    ExactEval s env (.logical op a b) (i + j + 2) v z :=
  left.branch (.logicalLeft env op b) (.expr env b) (fun _ _ => rfl)
    (resumeLogical hit env b) right.done right.short

end ExactEval

/-- A reached expression whose value and transition count depend only on
the listed bindings. The target may have a different heap, region, host
world and display. Each execution preserves its own state. -/
structure ReadEval (s : State w) (env : Env) (e : Expr) where
  reads : List Addr
  value : Val
  cost : Nat
  exactRun : ∀ {u : World} (t : State u), CellsAgree (· ∈ reads) t s → ExactEval t env e cost value t

namespace ReadEval

/-- Move the witness to a new checkpoint without rerunning the checker. -/
def transport (x : ReadEval s env e) (t : State u) (same : CellsAgree (· ∈ x.reads) t s) :
    ReadEval t env e :=
  ⟨x.reads, x.value, x.cost, fun z agree => x.exactRun z (agree.trans same)⟩

/-- GetBindingValue requires an initialized binding, including for a
reference copied without inspecting the referenced object. -/
def named {name : Name} {src : Addr} {v : Val} {mutable : Bool}
    (bound : env.vars.lookup name = some src) (live : s.cellAt src = some ⟨some v, mutable⟩) :
    ReadEval s env (.var name) :=
  ⟨[src], v, 1, by
    intro u t agree
    apply ExactEval.named
    simp only [readVar, bound, M.bind_apply, getState, (agree src (by simp)).trans live]
    rfl⟩

def unary? (op : UnOp) (x : ReadEval s env a) : Option (ReadEval s env (.unary op a)) := do
  let ⟨v, ordinary, hit⟩ ← ExactEval.unaryValue? s op x.value
  return ⟨x.reads, v, x.cost + 2, fun t same => (x.exactRun t same).unary ordinary (hit _ t)⟩

def binary? (op : BinOp) (x : ReadEval s env a) (y : ReadEval s env b) :
    Option (ReadEval s env (.binary op a b)) := do
  let ⟨v, hit⟩ ← ExactEval.binaryValue? op x.value y.value
  return ⟨x.reads ++ y.reads, v, x.cost + y.cost + 3, by
    intro u t same
    exact (x.exactRun t (same.mono fun _ h => List.mem_append_left _ h)).binary
      (y.exactRun t (same.mono fun _ h => List.mem_append_right _ h)) (hit u t)⟩

/-- The default classifier refuses opaque host handles. A successful
decision must be the same even in a world with HTMLDDA objects. -/
theorem uniformStop {op : LogOp} {v : Val} {stop : Bool}
    (hit : shortCircuits op v = .ok stop) (w : World) :
    shortCircuits op v w.hostObject = .ok stop := by
  cases op <;> cases v <;> first | exact hit | cases hit

def conditional {yes no : Expr} {chosen : Bool} (test : ReadEval s env a)
    (hit : toBoolean test.value = .ok chosen)
    (arm : ReadEval s env (if chosen then yes else no)) :
    ReadEval s env (.cond a yes no) :=
  ⟨test.reads ++ arm.reads, arm.value, test.cost + arm.cost + 2, by
    intro u t same
    have truth : toBoolean test.value u.hostObject = .ok chosen := by
      generalize test.value = v at hit ⊢
      cases v <;> first | exact hit | cases hit
    exact (test.exactRun t (same.mono fun _ h => List.mem_append_left _ h)).conditional truth
      (arm.exactRun t (same.mono fun _ h => List.mem_append_right _ h))⟩

def logical? (op : LogOp) (left : ReadEval s env a) (right : Unit → Option (ReadEval s env b)) :
    Option (ReadEval s env (.logical op a b)) := do
  match hit : shortCircuits op left.value with
  | .ok true => return ⟨left.reads, left.value, left.cost + 2, fun t same =>
      (left.exactRun t same).logicalStop (uniformStop hit _) b⟩
  | .ok false =>
    let rhs ← right ()
    return ⟨left.reads ++ rhs.reads, rhs.value, left.cost + rhs.cost + 2, by
      intro u t same
      exact (left.exactRun t (same.mono fun _ h => List.mem_append_left _ h)).logicalRight
        (uniformStop hit u) (rhs.exactRun t (same.mono fun _ h => List.mem_append_right _ h))⟩
  | .error _ => none

def check? (s : State w) (env : Env) : (e : Expr) → Option (ReadEval s env e)
  | .var name => do
    let ⟨src, bound⟩ ← (env.vars.lookup name).attach
    match live : s.cellAt src with
    | some ⟨some _, _⟩ => return named bound live
    | _ => none
  | .unary op a => do unary? op (← check? s env a)
  | .binary op a b => do binary? op (← check? s env a) (← check? s env b)
  | .logical op a b => do logical? op (← check? s env a) (fun _ => check? s env b)
  | .cond a yes no => do
    let test ← check? s env a
    match hit : toBoolean test.value with
    | .ok true => return conditional test hit (← check? s env yes)
    | .ok false => return conditional test hit (← check? s env no)
    | .error _ => none
  | e => match hit : e.literalValue? with
    | some v => some ⟨[], v, 1, fun _ _ => .literal hit⟩
    | none => none

end ReadEval

end CoreJS.Machine

end
