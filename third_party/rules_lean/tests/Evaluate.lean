module

public meta import Seed
meta import Transform
import Transform

-- Evaluating Transform.next also needs the IR of its ordinary import Step.
#guard Transform.next 2 == 5

/-- info: 5 -/
#guard_msgs in
#eval Transform.next 2

example : Transform.next 2 = 5 := by native_decide
