module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

namespace CoreJS.CalleeReadPrefix

/-- Arbitrary binding reads are safe when the computation only changes
its own region. Check the condition and both branches at smaller depth. -/
def readLocal : Expr → Bool
  | .cond c t e => readLocal c && readLocal t && readLocal e
  | e => e.allocOnly

def checkUnit (src fn : Addr) (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ x init =>
    let r := u.id + 1
    src.region != r && fn.region != r &&
      (u.env.vars.lookup x).all (fun a => a.region == r) && readLocal init
  | _ => false

/-- The linked binding and the heap object must both be outside every
region the prefix can modify. -/
def checkPrefix (src fn : Addr) (pre : List LinkedUnit) : Bool :=
  pre.all (checkUnit src fn)

theorem checkPrefix_snoc {src fn : Addr} {pre : List LinkedUnit} {u : LinkedUnit}
    (before : checkPrefix src fn pre = true) (next : checkUnit src fn u = true) :
    checkPrefix src fn (pre ++ [u]) = true := by
  simpa [checkPrefix, List.all_append, next] using before

end CoreJS.CalleeReadPrefix

end
