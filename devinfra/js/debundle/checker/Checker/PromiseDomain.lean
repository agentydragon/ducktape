module

public import EsmSplit.CoreJS.Host.HostPromise

public section

namespace Debundle.Checker

open CoreJS

/-- The worlds a result covers. The tag is computed from the proof used, not the
presence of promises on the command line. A result that used none covers every
world. A conditional row restricts the whole prefix. -/
abbrev Domain (ps : List HostPromise) (used : Bool) (w : World) :=
  used = true → HostPromise.Worlds ps w

theorem noPromises (w : World) (_ : True) : HostPromise.Worlds [] w :=
  fun _ h => nomatch h

end Debundle.Checker
end
