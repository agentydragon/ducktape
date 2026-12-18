module

public import Operations.JointPlacementMachine
public import Operations.MachineCapture
public import EsmSplit.CoreJS.BindingUpdate

public section

namespace EsmSplit.Approaches.Operations.ConstantCallPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Facts about the write in the store the preceding rows established. -/
inductive Write (s : State World.probe) : LinkedUnit → State World.probe → Prop where
  | lexical {id : Nat} {kind : DeclKind} {x : Name} {e : Expr} {env : Env} (lex : kind ≠ .var) (r : SharedPrefix.ResolvedWrite env x e)
      {v} (value : SharedPrefix.Source.Value s r.source v) :
      Write s (id, .decl kind x e, env) {s.assign r.dest v with region := 0}
  | varLiteral {id : Nat} {env : Env} {x : Name} {rhs : Expr} {dest : Addr} {old v : Val}
      (bound : env.vars.lookup x = some dest) (live : s.cellAt dest = some ⟨some old, true⟩)
      (lit : rhs.literalValue? = some v) :
      Write s (id, .decl .var x rhs, env) {s.assign dest v with region := 0}
  | assign {id : Nat} {env : Env} {x : Name} {rhs : Expr} {dest : Addr} {old v : Val} (bound : env.vars.lookup x = some dest)
      (live : s.cellAt dest = some ⟨some old, true⟩) (lit : rhs.literalValue? = some v) :
      Write s (id, .expr (.assign (.var x) rhs), env) {s.assign dest v with region := 0}

/-- The callee and marker are kept with the actual copied prefix and row order.
These facts describe the exchange without choosing an interpreter's fuel bound. -/
inductive Exchange : State World.probe → List LinkedUnit → List LinkedUnit → Prop where
  | call {s : State World.probe} {i j : Nat} {env other : Env} {f x y : Name} {rhs : Expr} {kind : DeclKind} {dst : Addr}
      (callee : SharedPrefix.Callee s env f) (target : env.vars.lookup x = some dst)
      (peer : MachineIntrinsicBudget.Capture [] s other y rhs kind)
      (sep : callee.src ≠ dst ∧ peer.dest ∉ callee.src :: callee.summary.cells ∧ dst ≠ peer.dest ∧ dst ∉ peer.source.cells) :
      Exchange s [(i, .decl .const x (.call (.var f) []), env), (j, .decl kind y rhs, other)]
        [(j, .decl kind y rhs, other), (i, .decl .const x (.call (.var f) []), env)]
  | calls {s : State World.probe} {i j : Nat} {env other : Env} {f g x y : Name} {dst mark : Addr}
      (a : SharedPrefix.Callee s env f) (ax : env.vars.lookup x = some dst)
      (b : SharedPrefix.Callee s other g) (by_ : other.vars.lookup y = some mark)
      (sep : dst ≠ mark ∧ mark ∉ a.src :: a.summary.cells ∧ dst ∉ b.src :: b.summary.cells) :
      Exchange s [(i, .decl .const x (.call (.var f) []), env), (j, .decl .const y (.call (.var g) []), other)]
        [(j, .decl .const y (.call (.var g) []), other), (i, .decl .const x (.call (.var f) []), env)]
  | reverse {s us vs} (step : Exchange s us vs) : Exchange s vs us
  | prepend {s u next us vs} (write : Write s u next) (rest : Exchange next us vs) :
      Exchange s (u :: us) (u :: vs)
  | ordered {s us out vs} (step : Exchange s us out) (rows : MachineExchange.Ordered out vs) : Exchange s us vs

structure Runs (ready : State World.probe) (us vs : List LinkedUnit) : Prop where
  exchange : Exchange ready us vs
  machine : ∀ w d n, Machine.runUnits (n+2) us (linkState w d ready) =
    Machine.runUnits (n+2) vs (linkState w d ready)

private def direct? (ready : State World.probe) : (a b : LinkedUnit) → Option (PLift (Runs ready [a,b] [b,a]))
  | (i, .decl .const x (.call (.var f) []), env), (j, .decl kind y rhs, other) => do
    let c ← SharedPrefix.callee? ready env f
    let ⟨dst, target⟩ ← (env.vars.lookup x).attach
    let peer ← MachineIntrinsicBudget.capture? [] ready other y rhs kind
    let .isTrue sep := (inferInstance : Decidable (c.src ≠ dst ∧ peer.dest ∉ c.src :: c.summary.cells ∧
      dst ≠ peer.dest ∧ dst ∉ peer.source.cells)) | none
    return ⟨⟨.call c target peer sep, by
      intro w d n
      apply MachineExchange.Framed.commute (MachineExchange.Framed.constantCall c target i (linkState w d ready) (fun _ _ => rfl) c.found)
        (MachineCapture.frame j peer (w := w) (by simp [HostPromise.Worlds]) d)
      refine ⟨sep.2.2.1, ?_, ?_⟩
      · exact sep.2.1
      · change dst ∉ (if kind == .var then peer.dest :: peer.source.cells else peer.source.cells)
        split <;> simp [sep.2.2.1, sep.2.2.2]⟩⟩
  | _, _ => none

private def calls? (s : State World.probe) : (a b : LinkedUnit) → Option (PLift (Runs s [a,b] [b,a]))
  | (i, .decl .const x (.call (.var f) []), env), (j, .decl .const y (.call (.var g) []), other) => do
    let a ← SharedPrefix.callee? s env f
    let b ← SharedPrefix.callee? s other g
    let ⟨dst, ax⟩ ← (env.vars.lookup x).attach
    let ⟨mark, by_⟩ ← (other.vars.lookup y).attach
    let .isTrue sep := (inferInstance : Decidable (dst ≠ mark ∧ mark ∉ a.src :: a.summary.cells ∧
      dst ∉ b.src :: b.summary.cells)) | none
    return ⟨⟨.calls a ax b by_ sep, fun w d n =>
      MachineExchange.Framed.commute
        (MachineExchange.Framed.constantCall a ax i (linkState w d s) (fun _ _ => rfl) a.found)
        (MachineExchange.Framed.constantCall b by_ j _ (fun _ _ => rfl) b.found) sep (n+2)⟩⟩
  | _, _ => none

private def pair? (s : State World.probe) (a b : LinkedUnit) : Option (PLift (Runs s [a,b] [b,a])) :=
  calls? s a b <|> direct? s a b <|> (direct? s b a).map fun ⟨r⟩ =>
    ⟨⟨.reverse r.exchange, fun w d n => (r.machine w d n).symm⟩⟩

private structure Row (s : State World.probe) (u : LinkedUnit) where
  budget : MachineDeclaration.Budget s u
  write : Write s u budget.next

private def row? (s : State World.probe) : (u : LinkedUnit) → Option (Row s u)
  | (id, .decl .var x rhs, env) => do
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    let ⟨v, lit⟩ ← rhs.literalValue?.attach
    match live : s.cellAt dest with
    | some ⟨some old, true⟩ =>
      return ⟨⟨4, {s.assign dest v with region := 0}, by
        intro fuel w _ d
        match fuel with
        | 0 | 1 => rfl
        | n+2 =>
          simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, show n+2 < 4 ↔ n < 2 by omega]
          exact SharedPrefix.varLiteral (s := linkState w d s) bound live lit n⟩, .varLiteral bound live lit⟩
    | _ => none
  | (id, .decl kind x e, env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let r ← SharedPrefix.resolve? env x e
    let ⟨budget, written⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    return ⟨budget, by
      obtain ⟨v, value, next⟩ := written.2
      rw [next]
      exact .lexical lex r value⟩
  | (id, .expr (.assign (.var x) rhs), env) => do
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    let ⟨v, lit⟩ ← rhs.literalValue?.attach
    match live : s.cellAt dest with
    | some ⟨some old, true⟩ =>
      let next : State World.probe := {s.assign dest v with region := 0}
      return ⟨⟨8, next, by
        intro fuel w _ d
        change inRegion id (Machine.execStmt fuel env (.expr (.assign (.var x) rhs))) _ = _
        rw [inRegion_result, SharedPrefix.assignBudget (s := {linkState w d s with region := id+1}) bound live lit]
        by_cases low : fuel < 8 <;> simp only [low, ↓reduceIte] <;> rfl⟩, .assign bound live lit⟩
    | _ => none
  | _ => none

private theorem Row.prepend {s : State World.probe} {u : LinkedUnit} {us vs : List LinkedUnit}
    (r : Row s u) (rest : Runs r.budget.next us vs) : Runs s (u :: us) (u :: vs) := by
  exact ⟨.prepend r.write rest.exchange, fun w d n =>
    MachinePrefix.congrCons u (r.budget.run (n+2) w trivial d) (rest.machine w d n)⟩

/-- Only the last two rows of the displaced prefix may exchange. Pass the
store actually established by each preceding row to the callee check. -/
private def saved? (s : State World.probe) : (us : List LinkedUnit) →
    Option ((out : List LinkedUnit) × PLift (Runs s us out))
  | [a,b] => do
    return ⟨[b,a], ← pair? s a b⟩
  | row :: a :: b :: tail => do
    let r ← row? s row
    let ⟨out, ⟨rest⟩⟩ ← saved? r.budget.next (a :: b :: tail)
    return ⟨row :: out, ⟨r.prepend rest⟩⟩
  | _ => none

/-- Check the displaced rows against the store established by their common
prefix, before attaching the unchanged suffix and export boundary. -/
def exchanged? (s : State World.probe) (us vs : List LinkedUnit) : Option (PLift (Runs s us vs)) := do
  -- Most moves contain no local call: do not resolve their prefix bindings.
  guard (us.any fun u => u.stmt matches .decl .const _ (.call (.var _) []))
  let ⟨out, ⟨step⟩⟩ ← saved? s us
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered out vs).toOption
  return ⟨⟨.ordered step.exchange ordered,
    fun w d n => (step.machine w d n).trans (congrFun (ordered.runs w n) _)⟩⟩

/-- Certify the call in the store established by the whole checked prefix. -/
def check? (work : MachineFamily.Prepared p q) (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work ×
      PLift (Exchange work.pair.before.ready work.left work.right)) := do
  let ⟨swapped⟩ ← exchanged? work.pair.before.ready work.left work.right
  let checked ← JointPlacement.finishMachineFor (fun _ => True) work saved (fun w _ => swapped.machine w)
  return (checked, ⟨swapped.exchange⟩)

end EsmSplit.Approaches.Operations.ConstantCallPlacement

end
