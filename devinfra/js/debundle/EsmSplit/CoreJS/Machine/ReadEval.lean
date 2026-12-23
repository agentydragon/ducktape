module

public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.Machine.MachineExpression

@[expose] public section

namespace CoreJS.Machine

variable {w u : World} {s : State w} {env : Env} {e a b : Expr}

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

def check? (s : State w) (env : Env) : (e : Expr) → Option (ReadEval s env e)
  | .var name => do
    let ⟨src, bound⟩ ← (env.vars.lookup name).attach
    match live : s.cellAt src with
    | some ⟨some _, _⟩ => return named bound live
    | _ => none
  | .unary op a => do unary? op (← check? s env a)
  | .binary op a b => do binary? op (← check? s env a) (← check? s env b)
  | e => match hit : e.literalValue? with
    | some v => some ⟨[], v, 1, fun _ _ => .literal hit⟩
    | none => none

end ReadEval

end CoreJS.Machine

end
