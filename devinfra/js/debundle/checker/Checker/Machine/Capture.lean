module

public import Checker.Machine.Exchange
public import Checker.Machine.IntrinsicBudget

public section

namespace Debundle.Checker.MachineCapture

open CoreJS CoreJS.LinkedBehavior

/-- Compare linked addresses, including aliases, at the reached store. -/
inductive First (ps : List HostPromise) (s : State World.probe) : LinkedUnit → LinkedUnit → Prop where
  | read {i j : Nat} {env scope : Env} {x y : Name} {kind peerKind : DeclKind} {e rhs : Expr}
      (capture : MachineIntrinsicBudget.Capture ps s env x e kind)
      (peer : MachineIntrinsicBudget.Capture ps s scope y rhs peerKind)
      (apart : capture.dest ≠ peer.dest)
      (left : peer.dest ∉ capture.source.cells) (right : capture.dest ∉ peer.source.cells) :
      First ps s (i, .decl kind x e, env) (j, .decl peerKind y rhs, scope)

@[expose] def frame {ps s env x e kind} (id : Nat)
    (c : MachineIntrinsicBudget.Capture ps s env x e kind)
    {w : World} (hw : HostPromise.Worlds ps w) (d : Display) :
    MachineExchange.Framed (id, .decl kind x e, env) (linkState w d s) :=
  MachineExchange.Framed.declaration
    ⟨c.source.cells, c.source.value, c.source.cost, fun _ same _ =>
      c.source.derivation.read (HostPromise.intrinsics_worlds hw) same⟩
    c.bound c.access.live (fun a h => (c.primitive a h).elim)

theorem First.machine {ps s a b} (seen : First ps s a b) :
    ∀ w, HostPromise.Worlds ps w → ∀ d fuel,
      Machine.runUnits fuel [a,b] (linkState w d s) = Machine.runUnits fuel [b,a] (linkState w d s) := by
  cases seen with
  | @read i j env scope x y kind peerKind e rhs capture peer apart left right =>
    apply MachineExchange.commuteFramedFor
    intro w hw d
    refine ⟨frame i capture hw d, frame j peer hw d, apart, ?_, ?_⟩
    · change peer.dest ∉ (if kind == .var then capture.dest :: capture.source.cells else capture.source.cells)
      split <;> simp [Ne.symm apart, left]
    · change capture.dest ∉ (if peerKind == .var then peer.dest :: peer.source.cells else peer.source.cells)
      split <;> simp [apart, right]

end Debundle.Checker.MachineCapture

end
