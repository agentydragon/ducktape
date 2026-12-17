module

public import Operations.LiveClosureSource

@[expose] public section

namespace EsmSplit.Approaches.Operations.ArgumentSource

open CoreJS CoreJS.Machine ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

structure Site where
  callee : Expr
  pre : List Expr
  op : BinOp
  left : Expr
  right : Expr
  rest : List Expr

def Site.expr (c : Site) : Expr :=
  .call c.callee (c.pre ++ .binary c.op c.left c.right :: c.rest)

/-- A spread leaves a single argument frame even when it supplied zero
or several values. Require the outer call to end the stack. -/
def prior : Nat → List Frame → Bool
  | 0, [.callArgs _ .undef] => true
  | i+1, .argTail _ :: k => prior i k
  | _, _ => false

theorem prior_count (values : List (List Val)) (callee : Val) (i : Nat) :
    prior i (values.map Frame.argTail ++ [.callArgs callee .undef]) = decide (i = values.length) := by
  induction values generalizing i with
  | nil => cases i <;> rfl
  | cons xs rest ih => cases i <;> simp [prior, ih]

inductive Position where
  | root
  | argument (index : Nat)

def selected : Position → Config → Bool
  | .root, (.ret (.val _), [.binaryRight _ _]) => true
  | .argument i, (.ret (.val _), .binaryRight _ _ :: .argHead _ false _ :: k) => prior i k
  | _, _ => false

/-- Follow the machine until the chosen binary expression has both operands.
Replace only the call hook for that conversion step, then resume the stock
continuation with exactly its remaining budget. -/
def seek (pos : Position) (dispatch : Nat → Call W) : Nat → Config → M W Ret
  | 0, _ => outOfFuel
  | n+1, c =>
    match c.stop? with
    | some done => done
    | none =>
      if selected pos c then
        Machine.step { Machine.hooks W n with call := dispatch n } c >>= Machine.run n
      else
        Machine.step (Machine.hooks W n) c >>= seek pos dispatch n

theorem seek_stock (pos : Position) (fuel : Nat) : seek (W := W) pos Machine.call fuel = Machine.run fuel := by
  induction fuel with
  | zero => rfl
  | succ n ih =>
    funext c
    rw [seek, Machine.run, ih]
    cases c.stop? (W := W) with
    | some => rfl
    | none => cases selected pos c <;> rfl

theorem root_conversion (dispatch : Nat → Call W) (n : Nat) (op : BinOp) (x y : Val) :
    seek .root dispatch (n+1) (.ret (.val y), [.binaryRight op x]) =
      (Next.over [] <$> guarded (do give (.val (← applyBinary (dispatch n) op x y))) >>= Machine.run n) := by
  rw [seek]
  rfl

/-- The saved callee, earlier values and remaining expressions survive
the cut. A conversion throw unwinds those same frames. -/
theorem conversion (dispatch : Nat → Call W) (n : Nat) (env : Env) (op : BinOp) (x y f : Val)
    (values : List (List Val)) (rest : List Expr) :
    let k := Frame.argHead env false rest :: (values.map Frame.argTail ++ [.callArgs f .undef])
    seek (.argument values.length) dispatch (n+1) (.ret (.val y), .binaryRight op x :: k) =
      (Next.over k <$> guarded (do give (.val (← applyBinary (dispatch n) op x y))) >>= Machine.run n) := by
  intro k
  have found : selected (.argument values.length) (.ret (.val y), .binaryRight op x :: k) = true := by
    simp [selected, k, prior_count]
  rw [seek, found]
  rfl

def Site.machineWith (c : Site) (dispatch : Nat → Call W) (env : Env) (fuel : Nat) : M W Val :=
  seek (.argument c.pre.length) dispatch fuel (.expr env c.expr, []) >>= Ret.val?

def Site.machine (c : Site) (source : Option (View p tree)) (env : Env) (fuel : Nat) : M W Val :=
  c.machineWith (match source with
    | some view => dispatchWith view
    | none => Machine.call) env fuel

theorem machine_stock (c : Site) (env : Env) (fuel : Nat) :
    c.machine (W := W) (p := p) (tree := tree) none env fuel =
      (Machine.run fuel (.expr env c.expr, []) >>= Ret.val?) := by
  simp only [Site.machine, Site.machineWith, seek_stock]

end EsmSplit.Approaches.Operations.ArgumentSource

end
