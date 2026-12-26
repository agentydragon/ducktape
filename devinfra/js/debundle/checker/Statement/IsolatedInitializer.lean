module

import Checker.Statement.Sites
import CoreJS.Machine.CallIsolation
public import CoreJS.Modules.LinkWorld
public import CoreJS.Frame.Heap.Region
public import CoreJS.Machine.Basic
import CoreJS.Fuel.Suspending

public section

namespace Debundle.Checker.IsolatedInitializer

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

/-- What survives a shared initializer is a region's cells *and* objects.
Other regions, the host, and the job queue may change. -/
structure Kept (r : Nat) (s : State w) (t : State w') : Prop where
  cells : ∀ a : Addr, a.region = r → t.cellAt a = s.cellAt a
  objects : ∀ a : Addr, a.region = r → t.objAt a = s.objAt a

end Debundle.Checker.IsolatedInitializer
end
