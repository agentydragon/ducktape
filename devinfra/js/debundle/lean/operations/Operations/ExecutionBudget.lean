module

public section

namespace EsmSplit.Approaches.Operations

/-- A wall-clock limit for a pure check in the one-shot CLI. Each phase gets
its own budget. Losing tasks may continue until process exit; callers must
not use this race to time out effects or as cancellation in a server. -/
def withinBudget (budgetMs : UInt32) (check : Unit → α) : IO (Option α) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (check ())
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs)
  IO.waitAny [run, timer.map fun _ => none]

end EsmSplit.Approaches.Operations

end
