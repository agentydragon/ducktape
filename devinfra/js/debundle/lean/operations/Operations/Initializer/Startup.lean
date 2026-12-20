module

public import Operations.Initializer.Readback
public import Operations.Machine.Sites
public import Operations.NestedInitializer
public import Operations.Reference
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.InitializerStartup

open CoreJS CoreJS.LinkedBehavior InitializerOutput NestedInitializer

variable {w : World} {p : Program} {d : Display} {n : Nat}

/-- A reached declaration with its actual remaining schedule. Each following
unit gets its original per-unit bound. -/
structure Site (link : CheckedLink p w d) (fuel id : Nat) where
  pre : List LinkedUnit
  env : Env
  dest : Name
  body : Expr
  tail : List LinkedUnit
  before : State w
  split : unitsOf link.linked = pre ++ (id, .decl .const dest body, env) :: tail
  ran : Machine.runUnits fuel pre link.ready = .ok () before

def site? (link : CheckedLink p w d) (fuel id : Nat) : Except String (Site link fuel id) := do
  let units := unitsOf link.linked
  let some i := units.findIdx? (·.id == id) | throw "missing initializer unit"
  match part : units.drop i with
  | (actual, .decl .const dest body, env) :: tail =>
    if eq : actual = id then
      match ran : Machine.runUnits fuel (units.take i) link.ready with
      | .ok () s => return ⟨units.take i, env, dest, body, tail, s,
          (List.take_append_drop i units).symm.trans (congrArg (units.take i ++ ·) (part.trans (by rw [eq]))), ran⟩
      | _ => throw "initializer prefix did not complete"
    else throw "different initializer unit"
  | _ => throw "expected a const declaration at the initializer site"

/-- Independent linked prefix at the budget the startup certificate uses. -/
structure Last (link : CheckedLink p w d) (fuel id : Nat) where
  pre : List LinkedUnit
  env : Env
  dest : Name
  body : Expr
  before : State w
  split : unitsOf link.linked = pre ++ [(id, .decl .const dest body, env)]
  ran : Machine.runUnits fuel pre link.ready = .ok () before

def last? (link : CheckedLink p w d) (fuel id : Nat) : Except String (Last link fuel id) := do
  let units := unitsOf link.linked
  let i := units.length - 1
  match tail : units.drop i with
  | [(actual, .decl .const dest body, env)] =>
    if exactId : actual = id then
      match ran : Machine.runUnits fuel (units.take i) link.ready with
      | .ok () s =>
        return ⟨units.take i, env, dest, body, s, by
          exact (List.take_append_drop i units).symm.trans
            (congrArg (units.take i ++ ·) (tail.trans (by rw [exactId]))), ran⟩
      | _ => throw "initializer prefix did not complete"
    else throw "requested initializer is not the terminal declaration"
  | _ => throw "expected a terminal const declaration"

variable {id : Nat} {link : CheckedLink p w d}

def Last.start (u : Last link (n+21) id) : State w := {u.before with region := id+1}

def Last.toSite (u : Last link fuel id) : Site link fuel id :=
  ⟨u.pre, u.env, u.dest, u.body, [], u.before, u.split, u.ran⟩

def Site.start (u : Site link (n+21) id) : State w := {u.before with region := id+1}

theorem Site.beforeDrain (u : Site link (n+21) id) {v : Val}
    (step : ∀ k, Machine.run (n+20) (.expr u.env u.body,k) u.start =
      Machine.run (n+15) (.ret (.val v),k) u.start) :
    beforeJobs w d (n+21) p = (do
      initVar u.env u.dest v
      modifyState fun s => {s with region := 0}
      Machine.runUnits (n+21) u.tail) u.start := by
  let k := [Machine.Frame.declStmt u.env .const u.dest]
  have stmt : Machine.execStmt (n+21) u.env (.decl .const u.dest u.body) u.start =
      (initVar u.env u.dest v >>= fun _ => pure .normal) u.start := by
    change (Machine.run (n+20) (.expr u.env u.body,k) >>= Machine.Ret.flow?) u.start = _
    rw [M.bind_apply, step k, ← M.bind_apply, MachineSites.finish _ _ _ (n+12)]
  simp only [beforeJobs, M.bind_apply, link.equation, u.split, MachineExchange.append, u.ran,
    Machine.runUnits, CoreJS.inRegion, modifyState]
  unfold Site.start at stmt
  rw [stmt]
  simp only [M.bind_apply]
  unfold Site.start
  cases initVar u.env u.dest v {u.before with region := id+1} with
  | ok _ bound => cases Machine.runUnits (n+21) u.tail {bound with region := 0} <;> rfl
  | _ => rfl

theorem Site.program (u : Site link (n+21) id) {v : Val}
    (step : ∀ k, Machine.run (n+20) (.expr u.env u.body,k) u.start =
      Machine.run (n+15) (.ret (.val v),k) u.start) :
    Machine.runProgram w d (n+21) p = (do
      initVar u.env u.dest v
      modifyState fun s => {s with region := 0}
      Machine.runUnits (n+21) u.tail
      Machine.drainJobs (n+21) (n+21)) u.start := by
  rw [MachineCheckpoint.finish, u.beforeDrain step]
  simp only [M.bind_apply, Res.bindM, modifyState]
  cases initVar u.env u.dest v u.start with
  | ok _ bound => cases Machine.runUnits (n+21) u.tail {bound with region := 0} <;> rfl
  | _ => rfl

theorem Last.program (u : Last link (n+21) id) {v : Val}
    (step : ∀ k, Machine.run (n+20) (.expr u.env u.body,k) u.start =
      Machine.run (n+15) (.ret (.val v),k) u.start) :
    Machine.runProgram w d (n+21) p = (do
      initVar u.env u.dest v
      modifyState fun s => {s with region := 0}
      Machine.drainJobs (n+21) (n+21)) u.start := by
  simpa only [Site.start, Last.start, Last.toSite, Machine.runUnits, pure_bind] using u.toSite.program step

/-- A certificate for both exact machine runs and the full projected
successful state, in the selected world and display. -/
structure Completed (before after : Program) (w : World) (d : Display) (q : Nat) where
  final : State w
  candidate : State w
  original : Machine.runProgram w d referenceFuel before = .ok () final
  replaced : Machine.runProgram w d referenceFuel after = .ok () candidate
  projected : final = candidate.put q #[] #[]

/-- Reuse the original admission proof, without adding any host promise. -/
theorem Completed.transfer {ps : List HostPromise} {before after : Program} {q : Nat}
    (h : Completed before after w d q) (admitted : HostPromise.Worlds ps w) :
    StartupCompletes ps after d w referenceFuel := ⟨admitted, _, h.replaced⟩

abbrev budget := referenceFuel - 21

/-- The prefix reached the declaration. Both expression proofs deliver the
same value to their actual saved frames at the reference budget. -/
structure Pivot {prior : ReadbackContext} {out : Readback prior} {w : World} {d : Display}
    (src : Site (out.linked.before.forWorld w d) (budget+21) out.siteId)
    (dst : Site (out.linked.after.forWorld w d) (budget+21) out.siteId) where
  value : Val
  left : ∀ k, Machine.run (budget+20) (.expr src.env src.body,k) src.start =
    Machine.run (budget+15) (.ret (.val value),k) src.start
  right : ∀ k, Machine.run (budget+20) (.expr dst.env dst.body,k) dst.start =
    Machine.run (budget+15) (.ret (.val value),k) dst.start

def pivot {prior : ReadbackContext} (out : Readback prior) (w : World) [DecidableEq w.σ] (d : Display)
    (src : Site (out.linked.before.forWorld w d) (budget+21) out.siteId)
    (dst : Site (out.linked.after.forWorld w d) (budget+21) out.siteId) :
    Except String (Pivot (out := out) src dst) := do
  let q := out.helperId.toNat + 1
  unless src.dest == dst.dest && src.env.vars.lookup src.dest == dst.env.vars.lookup dst.dest do
    throw "initializer destination changed"
  let s := src.start
  let t := dst.start
  let some ⟨row⟩ := StateMatch.state s (t.put q #[] #[]) | throw "initializer prefix differs outside helper row"
  match shape : src.body with
  | .call (.var name) [] =>
    let some wrap := InitializerCallBody.ClosureAt.check t src.env (.call (.var name) []) dst.env dst.body |
      throw "initializer helper does not close over the source call"
    unless t.region != q && wrap.addr.region == q && (dst.env.vars.lookup wrap.name).any (·.region == q) do
      throw "helper must be installed in the reserved row, outside the running unit"
    let some ⟨v, inner⟩ := Local.check t src.env name | throw "expected a plain local arrow returning a number or binding"
    let allowed := fun (node : HeapNode) => node.addr.region != q
    if safe : inner.closed.nodes.all allowed ∧ wrap.closed.nodes.all allowed ∧
        accessOk t [] allowed ∧ inner.addr.region ≠ q ∧ inner.live.cell.region ≠ q ∧
        v.nodes.all allowed then
      have original := inner.project safe.2.2.2.2.1 safe.2.2.2.1
        (by simpa [Env.Safe, allowed, NestedInitializer.Outside] using List.all_eq_true.mp safe.1)
      have projected : Local s src.env name v := row.symm ▸ original
      have both := calls projected inner wrap
      return ⟨v, fun k => by rw [shape]; exact (both k [] budget).1, fun k => (both [] k budget).2⟩
    else throw "initializer can reach the private row"
  | _ => throw "expected a local source call"

def checkSites {prior : ReadbackContext} (out : Readback prior) (w : World) [DecidableEq w.σ] (d : Display)
    (src : Site (out.linked.before.forWorld w d) (budget+21) out.siteId)
    (dst : Site (out.linked.after.forWorld w d) (budget+21) out.siteId) :
    Except String (Completed prior.installed out.next.installed w d (out.helperId.toNat + 1)) := do
  let q := out.helperId.toNat + 1
  let s := src.start
  let t := dst.start
  let ⟨v, reduceSrc, reduceDst⟩ ← pivot out w d src dst
  have left := src.program reduceSrc
  have right := dst.program reduceDst
  match old : (do
      initVar src.env src.dest v
      modifyState fun s => {s with region := 0}
      Machine.runUnits (budget+21) src.tail
      Machine.drainJobs (budget+21) (budget+21)) s with
  | .ok () before =>
    match new : (do
        initVar dst.env dst.dest v
        modifyState fun s => {s with region := 0}
        Machine.runUnits (budget+21) dst.tail
        Machine.drainJobs (budget+21) (budget+21)) t with
    | .ok () after =>
      let some ⟨same⟩ := StateMatch.state before (after.put q #[] #[]) | throw "initializer checkpoint differs"
      return ⟨before, after, left.trans old, right.trans new, same⟩
    | _ => throw "candidate continuation did not complete"
  | _ => throw "source continuation did not complete"

def check {prior : ReadbackContext} (out : Readback prior) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String (Completed prior.installed out.next.installed w d (out.helperId.toNat + 1)) := do
  let src ← last? (out.linked.before.forWorld w d) (budget+21) out.siteId
  let dst ← last? (out.linked.after.forWorld w d) (budget+21) out.siteId
  checkSites out w d src.toSite dst.toSite

def checkWithSuffix {prior : ReadbackContext} (out : Readback prior) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String (Completed prior.installed out.next.installed w d (out.helperId.toNat + 1)) := do
  let src ← site? (out.linked.before.forWorld w d) (budget+21) out.siteId
  let dst ← site? (out.linked.after.forWorld w d) (budget+21) out.siteId
  checkSites out w d src dst

def checkPublicCells {prior : ReadbackContext} (out : Readback prior) : Except String Unit := do
  for name in prior.originalModules do
    let before ← EntryExports.resolve name out.linked.before.linked
    let after ← EntryExports.resolve name out.linked.after.linked
    unless decide (before.Perm after) do throw s!"{name}: changed public export cells"

/-- Startup admission checks this particular world/display at the reference
budget. Public export names must still resolve to the original live cells. -/
def checkEmittedAt (terminal : Bool) (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String ((out : Readback prior) × Completed prior.installed out.next.installed w d
      (out.helperId.toNat + 1)) := do
  let out ← readback prior caller provider site helper callerRead providerRead
  checkPublicCells out
  return ⟨out, ← if terminal then check out w d else checkWithSuffix out w d⟩

def checkEmitted (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String ((out : Readback prior) × Completed prior.installed out.next.installed w d
      (out.helperId.toNat + 1)) :=
  checkEmittedAt true prior caller provider site helper callerRead providerRead w d

def checkEmittedWithSuffix (prior : ReadbackContext) (caller provider : String) (site : FileUnitOrdinal) (helper : String)
    (callerRead providerRead : NativeJs.ResolvedProgram) (w : World) [DecidableEq w.σ] (d : Display) :
    Except String ((out : Readback prior) × Completed prior.installed out.next.installed w d
      (out.helperId.toNat + 1)) :=
  checkEmittedAt false prior caller provider site helper callerRead providerRead w d

end EsmSplit.Approaches.Operations.InitializerStartup

end
