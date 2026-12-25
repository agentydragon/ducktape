module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Machine.ReadEval
public import EsmSplit.CoreJS.Modules.LinkWorld

@[expose] public section

namespace CoreJS.Machine.ReadEvalExamples

open LinkedBehavior

def left : Addr := ⟨1, 0⟩
def right : Addr := ⟨1, 1⟩
def env : Env := ⟨[("x", left), ("y", right)], .undef, none⟩

def store (y : Option Val) : State World.probe :=
  { initialState World.probe 1 [] with
    cells := #[#[], #[⟨some (.str "a"), false⟩, ⟨y, true⟩, ⟨none, false⟩]] }

def init : Expr := .binary .add (.unary .toString (.var "x")) (.var "y")

def checked : ReadEval (store (some (.str "b"))) env init :=
  (ReadEval.check? (store (some (.str "b"))) env init).get (by rfl)

theorem inputs : checked.reads = [left, right] := rfl

/-- A linked initializer after an unrelated binding has been initialized.
Both operands and the final empty continuation count toward the cutoff. -/
theorem replay (w : World) (d : Display) (n : Nat) (v : Val) :
    let t := linkState w d ((store (some (.str "b"))).assign ⟨1, 2⟩ v)
    (hooks w n).expr env init t = if n < 8 then .fuel else .ok (.str "ab") t := by
  intro t
  let updated := (store (some (.str "b"))).assign ⟨1, 2⟩ v
  have same : CellsAgree (· ∈ checked.reads) updated (store (some (.str "b"))) := by
    intro a mem
    rw [inputs] at mem
    simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
    rcases mem with rfl | rfl <;> rfl
  exact ((checked.transport updated same).exactRun t (fun _ _ => rfl)).result n

theorem changed_input :
    ¬CellsAgree (· ∈ checked.reads) (store (some (.str "c"))) (store (some (.str "b"))) := by
  intro same
  have different : (store (some (.str "c"))).cellAt right ≠ (store (some (.str "b"))).cellAt right := by
    decide
  exact different (same right (by simp [inputs]))

/-- A missing name, a dangling address and a present uninitialized binding
all lack a successful read. Only the last one is a TDZ. -/
theorem unavailable :
    ReadEval.check? (store none) env (.var "missing") = none ∧
    ReadEval.check? (initialState World.probe 1 []) env (.var "x") = none ∧
    ReadEval.check? (store none) env init = none := by
  exact ⟨rfl, rfl, rfl⟩

theorem tdz : run 2 (.expr env (.var "y"), []) (store none) =
    .throw (.error .reference "cannot access 'y' before initialization") (store none) := rfl

theorem object_addition (a : Addr) :
    (ReadEval.check? (store (some (.obj a))) env (.var "y")).map (·.value) = some (.obj a) ∧
    ReadEval.check? (store (some (.obj a))) env init = none := ⟨rfl, rfl⟩

/-- Both skipped operands name the same uninitialized binding. Changing
that binding cannot alter the selected value or its exact cutoff. -/
def choice : Expr := .cond (.bool false) (.var "y") (.logical .nullish (.var "x") (.var "y"))

theorem skipped (w : World) (d : Display) (n : Nat) (y : Option Val) :
    let t := linkState w d (store y)
    (hooks w n).expr env choice t = if n < 7 then .fuel else .ok (.str "a") t := by
  intro t
  let selected := (ReadEval.check? (store none) env choice).get (by rfl)
  have reads : selected.reads = [left] := rfl
  have same : CellsAgree (· ∈ selected.reads) t (store none) := by
    intro a mem
    rw [reads] at mem
    obtain rfl := List.mem_singleton.mp mem
    rfl
  exact (selected.exactRun t same).result n

/-- Short-circuiting returns the operand itself. An ordinary false value
is not nullish. A taken right operand contributes its own read and cost. -/
theorem logical :
    let check := fun op v => (ReadEval.check? (store (some v)) env
      (.logical op (.var "y") (.var "x"))).map fun r => (r.reads, r.value, r.cost)
    check .and .null = some ([right], .null, 3) ∧
    check .and (.bool true) = some ([right, left], .str "a", 4) ∧
    check .or (.bool false) = some ([right, left], .str "a", 4) ∧
    check .or (.bool true) = some ([right], .bool true, 3) ∧
    check .nullish (.bool false) = some ([right], .bool false, 3) ∧
    check .nullish .undef = some ([right, left], .str "a", 4) := by
  exact ⟨rfl, rfl, rfl, rfl, rfl, rfl⟩

theorem selectedTDZ :
    ReadEval.check? (store none) env (.cond (.bool true) (.var "y") (.var "x")) = none ∧
    ReadEval.check? (store none) env (.logical .nullish .null (.var "y")) = none ∧
    ReadEval.check? (store none) env (.logical .and (.bool true) (.var "y")) = none ∧
    ReadEval.check? (store none) env (.logical .or (.bool false) (.var "y")) = none :=
  ⟨rfl, rfl, rfl, rfl⟩

theorem hostDecision (name : String) (op : LogOp) :
    let s := store (some (.host name))
    ReadEval.check? s env (.cond (.var "y") .null .undef) = none ∧
    ReadEval.check? s env (.logical op (.var "y") .null) = none := by
  cases op <;> exact ⟨rfl, rfl⟩

end CoreJS.Machine.ReadEvalExamples

end
