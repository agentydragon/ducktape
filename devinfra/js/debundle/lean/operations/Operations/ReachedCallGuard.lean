module

public import Operations.ReachedCallEffects

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReachedCallGuard

open CoreJS CoreJS.LinkedBehavior MachineProjection ReachedCallEffects

/-- Reuse every operand, branch choice, cost and reached cell in the read tree. -/
theorem keepRead {s t : State World.probe} {env e v cells cost}
    (h : Derivation [] s env e v cells cost) (same : Preserves s cells t) :
    Derivation [] t env e v cells cost := by
  induction h with
  | literal hit => exact .literal hit
  | named linked live => exact .named linked ((same _ List.mem_cons_self).trans live)
  | direct mem _ => simp at mem
  | binary _ _ op left right =>
    exact .binary (left fun a ha => same a (List.mem_append_left _ ha))
      (right fun a ha => same a (List.mem_append_right _ ha)) op
  | conditional _ truth _ cond branch =>
    exact .conditional (cond fun a ha => same a (List.mem_append_left _ ha)) truth
      (branch fun a ha => same a (List.mem_append_right _ ha))

structure Guard (s t : State World.probe) (cells : List Addr) (fn : Addr) : Prop where
  bindings : Preserves s cells t
  object : t.objAt fn = s.objAt fn

variable {s t : State World.probe} {env : Env} {f x : Name} {i : Nat}

def carryReader (c : SharedPrefix.Callee s env f) (g : Guard s t (c.src :: c.summary.cells) c.fn) :
    SharedPrefix.Callee t env f where
  toReturnCallee := { c.toReturnCallee with
    cell := (g.bindings _ List.mem_cons_self).trans c.cell
    found := g.object.trans c.found }
  summary := { c.summary with
    derivation := keepRead c.summary.derivation (fun a h => g.bindings a (List.mem_cons_of_mem _ h)) }
  primitive := c.primitive

def carryWriter (h : Writer s i env f x) (g : Guard s t [h.src,h.call.cell] h.call.fn) :
    Writer t i env f x :=
  ⟨h.src, h.dst, h.fn, h.mutable, h.linked, (g.bindings _ List.mem_cons_self).trans h.live, h.target,
    { h.call with
      found := g.object.trans h.call.found
      live := (g.bindings h.call.cell (by simp)).trans h.call.live }⟩

/-- Carry a checked lexical peer as well as the call. For this sufficient
frame the destination's binding and all source reads are preserved. -/
def carryPeer {scope y rhs} (p : MachineIntrinsicBudget.Capture [] s scope y rhs .const)
    (same : Preserves s (p.dest :: p.source.cells) t) : MachineIntrinsicBudget.Capture [] t scope y rhs .const where
  dest := p.dest
  source := { p.source with
    derivation := keepRead p.source.derivation (fun a h => same a (List.mem_cons_of_mem _ h)) }
  bound := p.bound
  access := (same _ List.mem_cons_self).symm ▸ p.access
  primitive := p.primitive

theorem readerEffect (c : SharedPrefix.Callee s env f) (g : Guard s t (c.src :: c.summary.cells) c.fn) (dst : Addr) :
    readerEffects (carryReader c g) dst = readerEffects c dst := rfl

theorem writerEffect (h : Writer s i env f x) (g : Guard s t [h.src,h.call.cell] h.call.fn) :
    (carryWriter h g).effects = h.effects := rfl

variable {j : Nat} {kind : DeclKind} {y : Name} {scope : Env} {rhs : Expr}

/-- Evidence returned by lexicalBudget?: the linked destination is present;
the literal or live alias writes its reached value in exactly that cell. -/
abbrev Realized (r : SharedPrefix.ResolvedWrite scope y rhs)
    (b : MachineDeclaration.Budget s (j, .decl kind y rhs, scope)) :=
  (s.cellAt r.dest).isSome = true ∧
  ∃ v, r.source.Value s v ∧ b.next = {s.assign r.dest v with region := 0}

/-- The peer allocates nothing and restores region zero. Only equality at the
actual callee object is needed in addition to the protected binding records. -/
theorem afterPeer {r : SharedPrefix.ResolvedWrite scope y rhs}
    {b : MachineDeclaration.Budget s (j, .decl kind y rhs, scope)} (done : Realized r b)
    {cells : List Addr} (away : r.dest ∉ cells) (fn : Addr) : Guard s b.next cells fn := by
  obtain ⟨_, v, _, post⟩ := done
  rw [post]
  exact ⟨fun a ha => s.cellAt_assign_other r.dest v a (fun eq => away (eq ▸ ha)), rfl⟩

/-- Successful singleton steps establish the exact state required by the
carried guard. A fuel result has no continuation. -/
theorem peerRuns {r : SharedPrefix.ResolvedWrite scope y rhs}
    {b : MachineDeclaration.Budget s (j, .decl kind y rhs, scope)} (lex : kind ≠ .var)
    (done : Realized r b) (w : World) (d : Display) (n : Nat) :
    let row : LinkedUnit := (j, .decl kind y rhs, scope)
    runUnits n [row] (linkState w d s) = (if n < 2 then .fuel else .ok () (linkState w d b.next)) ∧
    Machine.runUnits n [row] (linkState w d s) =
      (if n < b.threshold then .fuel else .ok () (linkState w d b.next)) := by
  obtain ⟨_, v, value, post⟩ := done
  constructor
  · rw [runUnits_cons_apply, LexicalExchange.postWrite r lex value, post]
    by_cases low : n < 2 <;> simp only [low, ↓reduceIte] <;> rfl
  · exact MachinePrefix.runCons _ [] (b.run n w trivial d)

theorem dispatchChanged {src fn heapFn : Addr} {writable : Bool} {rest : List Addr} (n : Float)
    (old : s.cellAt src = some ⟨some (.obj fn), writable⟩) :
    ¬Guard s {s.assign src (.num n) with region := 0} (src :: rest) heapFn := by
  intro g
  have kept := g.bindings src List.mem_cons_self
  change (s.assign src (.num n)).cellAt src = s.cellAt src at kept
  simp [State.cellAt_assign_self, old] at kept

end EsmSplit.Approaches.Operations.ReachedCallGuard

end
