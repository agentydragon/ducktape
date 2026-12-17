module

public import EsmSplit.CoreJS.LinkedRun
public import EsmSplit.CoreJS.OrderedLinks
public import EsmSplit.CoreJS.OrderedRun

public section

namespace CoreJS.HoistedFunctionLink

/-- The ordinary evaluator preserves the complete bounded result of ordered
links, including the distinction between empty and inert-only schedules. -/
theorem OrderedLinks.equalRuns {source candidate : Program} (proof : OrderedLinks source candidate)
    (w : World) (display : Display) (fuel : Nat) :
    runProgram w display fuel source = runProgram w display fuel candidate := by
  obtain ⟨pair, ready, root, empty, same, _⟩ := proof
  refine pair.run_of_active ready root empty w display runUnits ?_ runUnits_filter_inert fuel ?_
  · intro units s
    cases units with
    | nil => rfl
    | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl
  · intro n
    exact congrFun (runUnits_same (n+1) same) _

end CoreJS.HoistedFunctionLink

end
