module

public import Operations.Callback.Binding
public import Operations.Display.Writer
public import Operations.Host.Isolation
public import Operations.Machine.DirectCall
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.AbruptRegion
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.KeyLookup
public import EsmSplit.CoreJS.Machine.MachineCallIsolation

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
    (fuel : Nat) (e : Val) (early late : Res w Unit) : Prop :=
  Aliases w p k ∧ Aliases w q k ∧
    ∃ s t u v, early = .throw e s ∧ late = .throw e t ∧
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
    c.Written k old (fuel + 16) e.val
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

private theorem returnReply (a : AtRequest program d n s op argument result) {v : Primitive}
    (primitive : argument = arg.val)
    (reply : w.talk (.host op (.prim .undef) [.prim arg] false) s.world.state =
      (.done (.prim v), next)) :
    a.cut.production = .ok v.val (update s next) := by
  rw [a.dispatch primitive, Machine.converse]
  simp only [conversationStep, M.bind_apply, talk_apply, reply]
  rfl

/-- A return initializes the result before running the actual remaining
units at the original statement budget, with the queue still intact. -/
theorem returned (a : AtRequest program d n s op argument result) {v : Primitive}
    (primitive : argument = arg.val)
    (reply : w.talk (.host op (.prim .undef) [.prim arg] false) s.world.state =
      (.done (.prim v), next)) :
    beforeJobs w d (n+15) program =
      Machine.runUnits (n+15) a.cut.rest { (update s next).assign result v.val with region := 0 } := by
  rw [(a.reached.returned (a.returnReply primitive reply)).2.2.2, MachineSites.Cut.after, a.destination]

end AtRequest

/-- Rejoin at the publication boundary for any returned value and store,
including the effects and pending jobs of callbacks during dispatch. -/
private theorem WriterWindow.resumeReturn (c : WriterWindow p q w d n) (v : Val) (s : State w) :
    let t := { (s.assign c.result v).assign c.cell (.bool c.flag) with region := 0 }
    c.early.cut.resume (.ok v (s.assign c.cell (.bool c.flag))) = .ok () t ∧
      c.late.cut.resume (.ok v s) = .ok () t := by
  simp only [MachineSites.Cut.resume, MachineSites.Cut.after, c.early.destination, c.late.destination]
  constructor
  · rw [c.terminal.runs w (n+13)]
    change Res.ok () { (s.assign c.cell (.bool c.flag)).assign c.result v with region := 0 } = _
    rw [State.assign_comm _ _ _ _ _ c.distinct]
  · let u := { s.assign c.result v with region := 0 }
    have write := SharedPrefix.literalWrite (s := u) (id := c.id) (kind := .const)
      (e := .bool c.flag) (v := .bool c.flag) (by decide) c.link rfl (n+13)
    rw [c.remaining.runs w (n+13), Machine.runUnits, M.bind_apply, write, ite_eq_right (by omega)]
    rfl

/-- A single observed dispatch determines both installed runs, even if the
host reenters JS before answering. A return rejoins at the FIFO checkpoint;
a throw keeps its raw value and the private write only on the early side. -/
theorem WriterWindow.realize (c : WriterWindow p q w d n)
    {r : Res w Val} (reply : c.late.cut.production = r) :
    let late := c.late.cut.resume r
    Machine.runProgram w d (n+15) q = MachineSites.checkpoint (n+15) late ∧
      Machine.runProgram w d (n+15) p = MachineSites.checkpoint (n+15) (match r with
        | .ok .. => late
        | _ => PrivateFrame.replay c.cell (.bool c.flag) late) := by
  obtain ⟨frame, _⟩ := Machine.isolatedCallFrame c.safe.isolated (n+5)
  have early : c.early.cut.production = PrivateFrame.replay c.cell (.bool c.flag) r := by
    rw [← reply]
    unfold MachineSites.Cut.production
    rw [c.early.operands.1, c.early.operands.2, c.early.state,
      c.late.operands.1, c.late.operands.2, c.late.state]
    exact (frame.replayAssign c.cell (.bool c.flag)).1
  rw [c.late.reached.program, c.early.reached.program, early, reply]
  refine ⟨rfl, congrArg (MachineSites.checkpoint (n+15)) ?_⟩
  cases r with
  | ok v s =>
    obtain ⟨l, r⟩ := c.resumeReturn v s
    exact l.trans r.symm
  | _ => rfl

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
  obtain ⟨a, b⟩ := c.resumeReturn v.val (update c.state next)
  have left : beforeJobs w d (n+15) p = .ok () t := by
    rw [c.early.reached.before, c.early.returnReply primitive reply]
    exact a
  have right : beforeJobs w d (n+15) q = .ok () t := by
    rw [c.late.reached.before, c.late.returnReply primitive reply]
    exact b
  exact ⟨left, right, MachineCheckpoint.production (error := none) left,
    MachineCheckpoint.production (error := none) right⟩

/-- A host can reenter and throw an object. The raw throw and all nodes visible
from it or handed handles agree, even if the callback changed the store.
The FIFO is retained on throw; its reachable graph is a separate observation. -/
theorem WriterWindow.thrownView (c : WriterWindow p q w d n) {e : Val} {t : State w}
    (reply : c.late.cut.production = .throw e t) :
    let s := t.assign c.cell (.bool c.flag)
    Machine.runProgram w d (n+15) p = .throw e s ∧
      Machine.runProgram w d (n+15) q = .throw e t ∧
      t.cellAt c.cell = some ⟨none, false⟩ ∧ View s e = View t e := by
  have runs := c.realize reply
  have atCall := reply
  unfold MachineSites.Cut.production at atCall
  rw [c.late.operands.1, c.late.operands.2, c.late.state] at atCall
  obtain ⟨_, safe, kept⟩ := Machine.isolatedCall c.safe.isolated (n+5) (.bool c.flag)
  change Machine.call (n+5) (.host c.operation) .undef [c.argument] c.state = _ at atCall
  rw [atCall] at safe kept
  refine ⟨runs.2, runs.1, kept.trans c.pending, ?_⟩
  have view := view_put safe.2 safe.1 (r := c.cell.region)
    (fun node h => by cases node with | obj => exact h | cell => exact h.1)
    (t.heap[c.cell.region]?.getD #[])
    ((t.cells[c.cell.region]?.getD #[]).modify c.cell.index fun b => { b with value := some (.bool c.flag) })
  simpa only [State.put, State.assign, set!_same rfl, modify_eq_set! _ _ _ #[]] using view

/-- Transfer the retained writer's observation after the actual late dispatch.
It can run callbacks before throwing; neither its argument nor its exception
has to be primitive. -/
theorem WriterWindow.machineWriter (c : WriterWindow p q w d n) {old : Bool} {fuel : Nat}
    {e : Val} {t : State w} (reply : c.late.cut.production = .throw e t)
    (writes : c.Written k old fuel e (.throw e (t.assign c.cell (.bool c.flag))) (.throw e t)) :
    c.Written k old fuel e (Machine.runProgram w d (n+15) p) (Machine.runProgram w d (n+15) q) ∧
      View (t.assign c.cell (.bool c.flag)) e = View t e := by
  obtain ⟨early, late, _, view⟩ := c.thrownView reply
  rw [early, late]
  exact ⟨writes, view⟩

end EsmSplit.Approaches.Operations.HostExchange

end
