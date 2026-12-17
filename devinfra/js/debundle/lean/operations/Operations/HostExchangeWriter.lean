module

public import Operations.CallbackBinding
public import Operations.DisplayWriter
public import Operations.HostIsolation
public import Operations.MachineDirectCall
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.KeyLookup

@[expose] public section

namespace EsmSplit.Approaches.Operations.HostExchange

open CoreJS CoreJS.LinkedBehavior CallbackDelivery

variable {p q : Program} {w : World} {d : Display} {n : Nat} {k : BindingSpec}

/-- One machine request at the exact state on its side of the write.
The two continuations need not have the same suffix. -/
structure AtRequest (program : Program) (d : Display) (n : Nat) (s : State w)
    (op : String) (argument : Val) (result : Addr) where
  cut : MachineSites.Cut w n .lexical
  reached : MachineSites.Reached program d cut
  operands : cut.callee = .host op ∧ cut.argument = argument
  destination : cut.result = result
  state : cut.atCall = s
  route : ExternalCall.eligible s op .undef [argument]

structure WriterWindow (p q : Program) (w : World) (d : Display) (n : Nat)
    extends Swap p q w d where
  operation : String
  argument : Val
  result : Addr
  distinct : cell ≠ result
  state : State w
  pending : state.cellAt cell = some ⟨none, false⟩
  early : AtRequest p d n (state.assign cell (.bool flag)) operation argument result
  late : AtRequest q d n state operation argument result
  safe : Isolation state cell entries (.host operation) argument
  terminal : MachineExchange.Ordered early.cut.rest []
  remaining : MachineExchange.Ordered late.cut.rest [(id, .decl .const x (.bool flag), env)]

/-- Run the installed prefixes on the machine. Require the complete
dispatch states to agree after accounting for exactly the private write. -/
def checkWriter (p q : Program) (w : World) [DecidableEq w.σ] (d : Display) (n count : Nat) :
    Except String (WriterWindow p q w d n) := do
  let swap ← checkSwap p q w d count
  let ⟨a, left⟩ ← MachineDirectCall.locate swap.a n (swap.pre.length + 1)
  let ⟨b, right⟩ ← MachineDirectCall.locate swap.b n swap.pre.length
  let .host op := b.callee | throw "not a host call"
  let ⟨early⟩ ← a.expect (.host op) b.argument
  let ⟨late⟩ ← b.expect (.host op) b.argument
  let some ⟨dest⟩ := SyntaxMatch.scalarEq a.result b.result | throw "different destination"
  let .isTrue distinct := (inferInstance : Decidable (swap.cell ≠ b.result)) | throw "same cell"
  let some ⟨pending⟩ := SyntaxMatch.scalarEq (b.atCall.cellAt swap.cell) (some ⟨none, false⟩)
    | throw "already initialized"
  let written := b.atCall.assign swap.cell (.bool swap.flag)
  let some ⟨same⟩ := StateMatch.state a.atCall written | throw "wrong state at dispatch"
  if route : ExternalCall.eligible written op .undef [b.argument] ∧
      ExternalCall.eligible b.atCall op .undef [b.argument] then
    let ⟨safe⟩ ← checkIsolation b.atCall swap.cell swap.entries (.host op) b.argument
    let ⟨terminal⟩ ← MachineExchange.checkOrdered a.rest []
    let ⟨remaining⟩ ← MachineExchange.checkOrdered b.rest
      [(swap.id, .decl .const swap.x (.bool swap.flag), swap.env)]
    return ⟨swap, op, b.argument, b.result, distinct, b.atCall, pending,
      ⟨a, left, early, dest, same, route.1⟩, ⟨b, right, late, rfl, rfl, route.2⟩, safe, terminal, remaining⟩
  throw "not a host conversation"

/-- Two public spellings resolve to the writer's one captured cell. -/
def Aliases (w : World) (p : Program) (k : BindingSpec) : Prop :=
  k.exported ≠ k.alias ∧ ∃ rows, exports w p = some rows ∧
    rows.lookup k.exported = some k.cell ∧ rows.lookup k.alias = some k.cell

/-- Transport the checked memberships through the installed namespace.
Permutation preserves lookup here because the public keys are unique. -/
theorem WriterWindow.aliases (c : WriterWindow p q w d n)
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
    bne_iff_ne.mp (c.safe.access.supplied k.cell (List.mem_map.mpr ⟨_, same.1, rfl⟩))⟩

/-- Deliver the retained handle through the machine's host protocol. -/
structure Write (k : BindingSpec) (old : Bool) (fuel : Nat) (s t : State w) : Prop where
  before : readCell k.cell s = .ok (.bool old) s
  delivered : (attempt (RetainedCallback.invokeMachine fuel k.slot) >>= toldOf) s =
    .ok (.value (.prim .undef)) t
  after : readCell k.cell t = .ok (.bool (!old)) t

/-- The writer observations start in the two actual abrupt states. -/
def WriterWindow.Written (c : WriterWindow p q w d n) (k : BindingSpec) (old : Bool)
    (fuel : Nat) (e : Primitive) (early late : Res w Unit) : Prop :=
  Aliases w p k ∧ Aliases w q k ∧
    ∃ s t u v, early = .throw e.val s ∧ late = .throw e.val t ∧
      Write k old fuel s u ∧ Write k old fuel t v ∧
      u.cellAt c.cell = some ⟨some (.bool c.flag), false⟩ ∧ v.cellAt c.cell = some ⟨none, false⟩ ∧
      VisibleFrame (Outside c.cell) u v

/-- A primitive throw strands the private initializer. A later call to
the registered Boolean writer updates both public names in each program
and leaves the private difference intact. The retained call has its own
machine budget. -/
theorem WriterWindow.writerAfterThrow (c : WriterWindow p q w d n)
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
    c.Written k old (fuel + 16) e
      (.throw e.val (update (c.state.assign c.cell (.bool c.flag)) next))
      (.throw e.val (update c.state next)) := by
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
  refine ⟨src, dst, s, t, _, _, rfl, rfl, deliver s held obj ((c.safe.exported c.flag next same.1).trans live),
    deliver t held obj live, ?_, ?_, (c.safe.frame c.flag next).assign k.cell (outsideVal _ _)⟩
  · rw [State.cellAt_assign_other _ _ _ _ apart.symm]
    change (c.state.assign c.cell (.bool c.flag)).cellAt c.cell = _
    rw [State.cellAt_assign_self, c.pending]
    rfl
  · rw [State.cellAt_assign_other _ _ _ _ apart.symm]
    exact c.pending

variable {arg e : Primitive} {next : w.σ}

namespace AtRequest

variable {program : Program} {s : State w} {op : String} {argument : Val} {result : Addr}

theorem dispatch (a : AtRequest program d n s op argument result) (primitive : argument = arg.val) :
    a.cut.production = Machine.converse (n+4) hostCode []
      (.host op (.prim .undef) [.prim arg] false) s := by
  change Machine.call (n+5) a.cut.callee .undef [a.cut.argument] a.cut.atCall = _
  rw [a.operands.1, a.operands.2, a.state]
  exact ExternalCall.machine_one a.route (by rw [primitive]; cases arg <;> rfl) (n+4)

/-- One primitive host throw bypasses both the initializer's assignment
and the rest of the program. Derive the final state from dispatch. -/
theorem thrown (a : AtRequest program d n s op argument result) (primitive : argument = arg.val)
    (reply : w.talk (.host op (.prim .undef) [.prim arg] false) s.world.state =
      (.throw (.prim e), next)) :
    Machine.runProgram w d (n+15) program = .throw e.val (update s next) := by
  have threw : a.cut.production = .throw e.val (update s next) := by
    rw [a.dispatch primitive, Machine.converse]
    simp only [conversationStep, M.bind_apply, talk_apply, reply]
    rfl
  exact (a.reached.thrown threw).2

/-- A return initializes the result before running the actual remaining
units at the original statement budget, with the queue still intact. -/
theorem returned (a : AtRequest program d n s op argument result) {v : Primitive}
    (primitive : argument = arg.val)
    (reply : w.talk (.host op (.prim .undef) [.prim arg] false) s.world.state =
      (.done (.prim v), next)) :
    beforeJobs w d (n+15) program =
      Machine.runUnits (n+15) a.cut.rest { (update s next).assign result v.val with region := 0 } := by
  have ok : a.cut.production = .ok v.val (update s next) := by
    rw [a.dispatch primitive, Machine.converse]
    simp only [conversationStep, M.bind_apply, talk_apply, reply]
    rfl
  rw [(a.reached.returned ok).2.2.2, MachineSites.Cut.after, a.destination]

end AtRequest

/-- The two schedules rejoin before any job runs. Even when the prefix
queued work, both production runs use the same state for the FIFO drain. -/
theorem WriterWindow.joined (c : WriterWindow p q w d n) {v : Primitive}
    (primitive : c.argument = arg.val)
    (reply : w.talk (.host c.operation (.prim .undef) [.prim arg] false) c.state.world.state =
      (.done (.prim v), next)) :
    let t := { ((update c.state next).assign c.result v.val).assign c.cell (.bool c.flag) with region := 0 }
    beforeJobs w d (n+15) p = .ok () t ∧ beforeJobs w d (n+15) q = .ok () t ∧
      Machine.runProgram w d (n+15) p = Machine.drainJobs (n+15) (n+15) t ∧
      Machine.runProgram w d (n+15) q = Machine.drainJobs (n+15) (n+15) t := by
  intro t
  have left : beforeJobs w d (n+15) p = .ok () t := by
    rw [c.early.returned primitive reply, c.terminal.runs w (n+13)]
    change Res.ok () { ((update c.state next).assign c.cell (.bool c.flag)).assign c.result v.val with region := 0 } = _
    rw [State.assign_comm _ _ _ _ _ c.distinct]
  have right : beforeJobs w d (n+15) q = .ok () t := by
    let s := { (update c.state next).assign c.result v.val with region := 0 }
    have write := SharedPrefix.literalWrite (s := s) (id := c.id) (kind := .const)
      (e := .bool c.flag) (v := .bool c.flag) (by decide) c.link rfl (n+13)
    rw [c.late.returned primitive reply, c.remaining.runs w (n+13), Machine.runUnits,
      M.bind_apply, write, ite_eq_right (by omega)]
    rfl
  exact ⟨left, right, MachineCheckpoint.production (error := none) left,
    MachineCheckpoint.production (error := none) right⟩

/-- The source has initialized the flag and the installed program has
not. Both dispatches see the same host state, so one reply suffices. -/
theorem WriterWindow.machineWriter (c : WriterWindow p q w d n) {old : Bool} {fuel : Nat}
    (primitive : c.argument = arg.val)
    (reply : w.talk (.host c.operation (.prim .undef) [.prim arg] false) c.state.world.state =
      (.throw (.prim e), next))
    (writes : c.Written k old fuel e
      (.throw e.val (update (c.state.assign c.cell (.bool c.flag)) next))
      (.throw e.val (update c.state next))) :
    c.Written k old fuel e (Machine.runProgram w d (n+15) p) (Machine.runProgram w d (n+15) q) := by
  rw [c.early.thrown primitive reply, c.late.thrown primitive reply]
  exact writes

end EsmSplit.Approaches.Operations.HostExchange

end
