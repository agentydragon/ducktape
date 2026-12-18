module

public import Operations.GuardedSeedPair
public import Operations.ScalarSchedule

public section

namespace EsmSplit.Approaches.Operations.IndexedCopySuffix

open CoreJS GuardedSeed ProjectedSchedule ScheduleFrontier

/-- Resolution evidence for the very row whose footprint the scan consumes. -/
structure Copy (u : LinkedUnit) where
  id : Nat
  env : Env
  name : Name
  seed : Name
  binding : Row env name seed
  exactRow : u = unit id env name seed

@[expose] def resolve : (u : LinkedUnit) → Option (Copy u)
  | (id, .decl .var name (.var seed), env) => do
    return ⟨id, env, name, seed, ← resolve? env name seed, rfl⟩
  | _ => none

@[expose] def Copy.access (c : Copy u) : Access :=
  ⟨[ScalarSchedule.key c.binding.src, ScalarSchedule.key c.binding.dest],
    [ScalarSchedule.key c.binding.dest]⟩

/-- Decode a dense source slot to its occurrence key before resolving the row. -/
@[expose] def rowAt (index : ScheduleIndex) (byKey : Nat → LinkedUnit) (i : Nat) :=
  byKey (ScheduleIndex.slot index.sourceKeys i)

@[expose] def effects (index : ScheduleIndex) (byKey : Nat → LinkedUnit) (i : Nat) : Effect :=
  (resolve (rowAt index byKey i)).map Copy.access

/-- This stronger all-rows invariant is only for a suffix of guarded copies
starting after their shared immutable source already holds the stated value. -/
@[expose] def Ready (index : ScheduleIndex) (byKey : Nat → LinkedUnit)
    (src : Addr) (v : Val) (s : State w) : Prop :=
  ∀ i ∈ index.source, ∃ c : Copy (rowAt index byKey i),
    resolve (rowAt index byKey i) = some c ∧ c.binding.src = src ∧ Guard c.binding s v

/-- Same-address destination writes may occur in source order. Preserving a
peer's writable status does not require preservation of its old value. -/
@[expose] def Keep (w : World) : Prop :=
  ∀ {e f x y p q} {a : Row e x p} {b : Row f y q} {s : State w} {v},
    Guard a s v → Guard b s v → a.src = b.src →
    Guard b {s.assign a.dest v with region := 0} v

private def plan {index : ScheduleIndex} {byKey} (ok : index.validate (effects index byKey) = true) : Plan where
  source := index.source
  target := index.target
  effect := effects index byKey
  rank := index.rank
  edge := fun _ _ => False
  accepted := ScheduleIndex.accepted ok
  legal := ScalarSchedule.legal List.nodup_range (fun _ _ h => h)
  free := fun _ _ _ _ _ _ h => h

private def cuts {index byKey} (ok : ScheduleIndex.validate index (effects index byKey) = true)
    {src v} {s : State w} (start : Ready index byKey src v s) (keep : Keep w)
    (run : List LinkedUnit → M w Unit)
    (normal : ∀ {u} (c : Copy u) {t z : State w}, Guard c.binding t v →
      run [u] t = .ok () z → z = {t.assign c.binding.dest v with region := 0})
    (swap : ∀ {u u'} (a : Copy u) (b : Copy u') {t : State w},
      Guard a.binding t v → Guard b.binding t v → a.binding.src = b.binding.src →
      a.binding.dest ≠ b.binding.dest → run [u,u'] t = run [u',u] t) :
    Cuts (plan ok) (rowAt index byKey) run s where
  I := fun _ => Ready index byKey src v
  initial := start
  step := by
    intro i hi _ t z _ before hit
    obtain ⟨a,_,sa,ga⟩ := before i hi
    rw [normal a ga hit]
    intro j hj
    obtain ⟨b,found,sb,gb⟩ := before j hj
    exact ⟨b, found, sb, keep ga gb (sa.trans sb.symm)⟩
  pair := by
    intro i hi j hj _ ind _ t _ _ ready
    obtain ⟨a,fa,sa,ga⟩ := ready i hi
    obtain ⟨b,fb,sb,gb⟩ := ready j hj
    change Independent (effects index byKey i) (effects index byKey j) at ind
    simp only [effects, fa, fb, Option.map_some] at ind
    obtain ⟨_, _, ha, hb, _, wr⟩ := ind
    cases ha; cases hb
    apply swap a b ga gb (sa.trans sb.symm)
    intro eq
    exact (wr _ List.mem_cons_self).2 (by simp [Copy.access, eq])

private theorem post {s z : State w} {d : Addr} {v : Val} {n cost : Nat}
    (hit : (if n < cost then Res.fuel else Res.ok () {s.assign d v with region := 0}) = .ok () z) :
    z = {s.assign d v with region := 0} := by
  split at hit <;> cases hit
  rfl

private theorem project {i : ScheduleIndex} {k : Nat → LinkedUnit} {f : List LinkedUnit → α}
    (ok : i.validate (effects i k) = true)
    (eq : f (i.source.map (rowAt i k)) = f (i.target.map (rowAt i k))) :
    f (i.sourceKeys.toList.map k) = f (i.targetKeys.toList.map k) := by
  have cover := (ScheduleIndex.checked ok).1
  rw [← cover.left, ← cover.right, List.map_map, List.map_map]
  exact eq

variable {w : World} {s : State w}

theorem evaluator {index byKey} (ok : ScheduleIndex.validate index (effects index byKey) = true)
    (start : Ready index byKey src v s) (keep : Keep w) (n : Nat) :
    runUnits n (index.sourceKeys.toList.map byKey) (s : State w) =
      runUnits n (index.targetKeys.toList.map byKey) s := by
  apply project (f := fun us => runUnits n us s) ok
  apply ProjectedSchedule.eval n (cuts ok start keep _ ?_ ?_)
  · intro u c t z g hit
    rw [c.exactRow, GuardedSeed.evaluator c.binding g] at hit
    exact post hit
  · intro u u' a b t ga gb hs hd
    rw [a.exactRow, b.exactRow]
    exact GuardedSeedPair.evaluator ga gb hs hd a.id b.id n

theorem machine {index byKey} (ok : ScheduleIndex.validate index (effects index byKey) = true)
    (start : Ready index byKey src v s) (keep : Keep w) (n : Nat) :
    Machine.runUnits n (index.sourceKeys.toList.map byKey) (s : State w) =
      Machine.runUnits n (index.targetKeys.toList.map byKey) s := by
  apply project (f := fun us => Machine.runUnits n us s) ok
  apply ProjectedSchedule.machine n (cuts ok start keep _ ?_ ?_)
  · intro u c t z g hit
    rw [c.exactRow, GuardedSeed.machine c.binding g] at hit
    exact post hit
  · intro u u' a b t ga gb hs hd
    rw [a.exactRow, b.exactRow]
    exact GuardedSeedPair.machine ga gb hs hd a.id b.id n

end EsmSplit.Approaches.Operations.IndexedCopySuffix

end
