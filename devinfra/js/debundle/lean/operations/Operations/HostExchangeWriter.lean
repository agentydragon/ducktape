module

public import Operations.CallbackBinding
public import Operations.DisplayWriter
public import Operations.HostExchange

@[expose] public section

namespace EsmSplit.Approaches.Operations.HostExchange

open CoreJS CoreJS.LinkedBehavior CallbackDelivery

variable {p q : Program} {w : World} {d : Display} {n : Nat} {k : BindingSpec}

/-- Two public spellings resolve to the writer's one captured cell. -/
def Aliases (w : World) (p : Program) (k : BindingSpec) : Prop :=
  k.exported ≠ k.alias ∧ ∃ rows, exports w p = some rows ∧
    rows.lookup k.exported = some k.cell ∧ rows.lookup k.alias = some k.cell

/-- Transport the checked memberships through the installed namespace.
Permutation preserves lookup here because the public keys are unique. -/
theorem Certificate.aliases (c : Certificate p q w d n)
    (names : k.exported ≠ k.alias) (unique : (c.entries.map Prod.fst).Nodup)
    (same : k.aliases c.entries) :
    Aliases w p k ∧ Aliases w q k ∧ k.cell ≠ c.cell := by
  have expose {r : Program} {rows : EntryExports.Bindings} (found : exports w r = some rows)
      (perm : c.entries.Perm rows) : Aliases w r k := by
    have keys := (perm.map Prod.fst).nodup_iff.mp unique
    have kept {name : Name} (member : (name, k.cell) ∈ c.entries) : rows.lookup name = some k.cell := by
      have mem := perm.mem_iff.mp member
      exact lookup_of_mem mem fun _ other => nodup_keys keys other mem
    exact ⟨names, rows, found, kept same.1, kept same.2⟩
  obtain ⟨src, dst, left, right, perm⟩ := c.sameExports w
  have eq := Option.some.inj (left.symm.trans c.publicCells)
  subst src
  exact ⟨expose c.publicCells (.refl _), expose right perm,
    bne_iff_ne.mp (c.access.supplied k.cell (List.mem_map.mpr ⟨_, same.1, rfl⟩))⟩

/-- Deliver the retained handle through the machine's host protocol. -/
structure Write (k : BindingSpec) (old : Bool) (fuel : Nat) (s t : State w) : Prop where
  before : readCell k.cell s = .ok (.bool old) s
  delivered : (attempt (RetainedCallback.invokeMachine fuel k.slot) >>= toldOf) s =
    .ok (.value (.prim .undef)) t
  after : readCell k.cell t = .ok (.bool (!old)) t

/-- A primitive throw strands the private initializer. A later call to
the registered Boolean writer updates both public names in each program
and leaves the private difference intact. Startup here is the checked
open exchange, with a separate machine budget for the retained call. -/
theorem Certificate.writerAfterThrow (c : Certificate p q w d n)
    (names : k.exported ≠ k.alias) (unique : (c.entries.map Prod.fst).Nodup)
    (same : k.aliases c.entries) {o : Obj} {key : DisplayKey} {closed : Env}
    {site : Option (Nat × Nat)} {old : Bool}
    (held : c.state.world.handed[k.slot]? = some k.callback)
    (obj : c.state.objAt k.callback = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (DisplayWriter.writer key k.lexical (!old) .normal site) closed []))
    (capture : closed.vars.lookup k.lexical = some k.cell)
    (live : c.state.cellAt k.cell = some ⟨some (.bool old), true⟩)
    (args : (freeStmts (DisplayWriter.writer key k.lexical (!old) .normal site).body).contains "arguments" = false)
    (nt : (freeStmts (DisplayWriter.writer key k.lexical (!old) .normal site).body).contains newTargetName = false)
    (next : w.σ) (e : Primitive) (fuel : Nat) :
    Aliases w p k ∧ Aliases w q k ∧
    ∃ s t u v, c.left (next, .error e) = .throw e.val s ∧ c.right (next, .error e) = .throw e.val t ∧
      Write k old (fuel + 16) s u ∧ Write k old (fuel + 16) t v ∧
      u.cellAt c.cell = some ⟨some (.bool c.flag), false⟩ ∧ v.cellAt c.cell = some ⟨none, false⟩ ∧
      VisibleFrame (Outside c.cell) u v := by
  obtain ⟨src, dst, apart⟩ := c.aliases names unique same
  let s := update (c.state.assign c.cell (.bool c.flag)) next
  let t := update c.state next
  have deliver (a : State w) (slot : a.world.handed[k.slot]? = some k.callback)
      (found : a.objAt k.callback = some o) (binding : a.cellAt k.cell = some ⟨some (.bool old), true⟩) :
      Write k old (fuel + 16) a (a.assign k.cell (.bool (!old))) := by
    have call := DisplayWriter.invoke found plain code capture binding trivial args nt fuel
    refine ⟨?_, DisplayWriter.report slot call, ?_⟩
    · simp only [readCell, M.bind_apply, getState, binding]; rfl
    · simp only [readCell, M.bind_apply, getState, State.cellAt_assign_self, binding]; rfl
  refine ⟨src, dst, s, t, _, _, rfl, rfl, deliver s held obj ((c.exported next same.1).trans live),
    deliver t held obj live, ?_, ?_, (c.frame next).assign k.cell (outsideVal _ _)⟩
  · rw [State.cellAt_assign_other _ _ _ _ apart.symm]
    change (c.state.assign c.cell (.bool c.flag)).cellAt c.cell = _
    rw [State.cellAt_assign_self, c.pending]
    rfl
  · rw [State.cellAt_assign_other _ _ _ _ apart.symm]
    exact c.pending

end EsmSplit.Approaches.Operations.HostExchange

end
