module

public import Operations.JointPlacementMachine
public import Operations.Reached.Record
public import EsmSplit.CoreJS.Equivalence.UnitMatch

public section

namespace EsmSplit.Approaches.Operations.DenseDecision

open CoreJS CoreJS.LinkedBehavior

/-- Use the record operation itself. Arrays (including spreads) go
through the single machine array budget in the ordinary expression fold. -/
def record? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) := do
  let ⟨t, _, ⟨built⟩⟩ ← ReachedRecord.build? s u
  return ⟨ReachedRecord.width u * 6 + 6, t, fun fuel w _ d => built.machine w d fuel⟩

private def literalSupplier (pre : List LinkedUnit) (cell : Addr) : Bool :=
  pre.any fun u => match u.stmt with
    | .decl .const x (.arr es) => u.env.vars.lookup x == some cell && es.all (· matches .str _)
    | _ => false

/-- For one adjacent swap, compare the declarations without the renamed
operand. This checks the destination, receiver and all untouched rows.
Both original traces must still read equal strings at this row. -/
private def rename? (rotated target : List LinkedUnit) (script : List Nat) (i : Nat) :
    Option Nat := do
  let [pos] := script | none
  guard (i == pos || i == pos+1)
  let a ← rotated[i]?
  let b ← target[i]?
  let .decl .const x (.arr [.spreadArg (.var src)]) := a.stmt | none
  let .decl .const y (.arr [.spreadArg (.var dst)]) := b.stmt | none
  guard (src != dst)
  let left ← a.env.vars.lookup src
  let right ← b.env.vars.lookup dst
  guard (literalSupplier (rotated.take pos) left && literalSupplier (target.take pos) right)
  let _ ← sameUnits? (rotated.set i (a.id, .decl .const x (.arr []), a.env))
    (target.set i (b.id, .decl .const y (.arr []), b.env))
  return a.id

/-- A changed binding uses unchanged syntax. Only a changed spread name
requires a separate snapshot comparison, identified by the original ID. -/
private def captures? (rotated target : List LinkedUnit) (script : List Nat) : Option (Option Nat) :=
  match compareUnits rotated target with
  | .ok _ => some none
  | .error why => match why.get with
    | .statement i _ => (rename? rotated target script i).map some
    | .scopeBinding i _ name => do
      let row ← rotated[i]?
      let peer ← target[i]?
      let .decl .const dst (.arr args) := row.stmt | none
      guard (name != dst && args.any fun
        | .spreadArg (.var src) => src == name
        | _ => false)
      -- Align only spread bindings in this declaration for the structural
      -- comparison. Trace each original environment below, including every
      -- supplier; the destination and other rows must match unchanged.
      let mut env := row.env
      for arg in args do
        if let .spreadArg (.var src) := arg then
          guard (src != dst)
          let replacement ← peer.env.vars.lookup src
          env := {env with vars := (src, replacement) :: env.vars}
      let _ ← sameUnits? (rotated.set i (row.id, row.stmt, env)) target
      return none
    | _ => none

/-- Alignment may redirect a spread operand, but only in a closed
native array calculation. Compare all other syntax and captures by
occurrence. This is permission to compare, never evidence that the
resulting arrays agree: both orders must still compose to equal stores. -/
def aligned? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (script : List Nat) : Option (PLift (HostPromise.nativeArrayIteration ∈ ps)) := do
  let .isTrue offered := (inferInstance : Decidable (HostPromise.nativeArrayIteration ∈ ps)) | none
  guard (MachineDenseSpread.closedSpread work.rows.before.full &&
    MachineDenseSpread.closedSpread work.rows.after.full)
  let index := work.left.foldl (init := ({} : Std.HashMap Nat LinkedUnit)) fun m u => m.insert u.id u
  let source ← work.right.mapM fun u => index[u.id]?
  let _ ← captures? source work.right script
  return ⟨offered⟩

/-- Filtering host reads can narrow observations, but cannot remove or
synthesize the separate native iterator contract. -/
theorem native_after_writes (written : List HostRef) (ps : List HostPromise) :
    HostPromise.nativeArrayIteration ∈ (HostPromise.withoutReads written ps).1 ↔
    HostPromise.nativeArrayIteration ∈ ps := by
  induction ps with
  | nil => simp [HostPromise.withoutReads]
  | cons p ps ih =>
    simp only [HostPromise.withoutReads]
    cases h : HostPromise.omitReads written p with
    | none =>
      have ne : HostPromise.nativeArrayIteration ≠ p := by
        intro eq
        subst p
        simp [HostPromise.omitReads, HostPromise.reads] at h
      simpa only [List.mem_cons, ne, false_or] using ih
    | some kept =>
      have same : HostPromise.nativeArrayIteration = kept.1 ↔ HostPromise.nativeArrayIteration = p := by
        unfold HostPromise.omitReads at h
        split at h
        · cases h
          exact Iff.rfl
        · cases p <;> try contradiction
          dsimp only at h
          split at h
          · cases h
            simp
          · contradiction
      simp only [List.mem_cons]
      exact or_congr same ih

/-- No amount of filtering unrelated host facts licenses a dense
exchange without the original deployment promise. -/
theorem aligned_without_native (written : List HostRef) {ps : List HostPromise}
    (missing : HostPromise.nativeArrayIteration ∉ ps) (work : MachineFamily.Prepared p q)
    (plan : List Nat) :
    aligned? (HostPromise.withoutReads written ps).1 work plan = none := by
  cases aligned? (HostPromise.withoutReads written ps).1 work plan with
  | none => rfl
  | some result =>
    exact False.elim (missing ((native_after_writes written ps).mp result.down))

end EsmSplit.Approaches.Operations.DenseDecision

end
