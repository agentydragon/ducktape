module

public import Operations.Machine.Exchange
public import Operations.Machine.Prefix
public import Operations.Schedule.Index
public import Operations.Scalar.Key

public section

namespace EsmSplit.Approaches.Operations.MachineExchange
open CoreJS ScheduleFrontier

/-- Only certified accesses can participate in an inversion. A barrier
still runs; facts for later rows must hold after every successful return. -/
structure Action where
  unit : LinkedUnit
  effect : Effect

@[expose] def access (reads : List Addr) (cell : Addr) : Access :=
  ⟨reads.map ScalarSchedule.key, [ScalarSchedule.key cell]⟩

@[expose] def Action.Enabled (a : Action) (s : State w) : Prop :=
  ∀ fx, a.effect = some fx → ∃ x : Framed a.unit s, fx = access x.reads x.cell

@[expose] def ReadyFor (enabled : Action → State w → Prop) : List Action → State w → Prop
  | [], _ => True
  | a :: xs, s => enabled a s ∧ ∀ n t, Machine.runUnits n [a.unit] s = .ok () t → ReadyFor enabled xs t

abbrev Ready {w : World} := ReadyFor (w := w) Action.Enabled

/-- Every effect vocabulary must justify moving an independent pair
and preserve the preconditions of all subsequent rows. -/
abbrev ExchangeLaw (enabled : Action → State w → Prop) :=
  ∀ {a b : Action} {tail : List Action} {s : State w},
    ScheduleFrontier.Independent a.effect b.effect →
    ReadyFor enabled (a :: b :: tail) s →
    ReadyFor enabled (b :: a :: tail) s ∧ ∀ fuel,
      Machine.runUnits fuel [a.unit,b.unit] s = Machine.runUnits fuel [b.unit,a.unit] s

private theorem apart {a b : LinkedUnit} {s t : State w} (x : Framed a s) (y : Framed b t)
    (free : ScheduleFrontier.Independent (some (access x.reads x.cell)) (some (access y.reads y.cell))) :
    x.cell ≠ y.cell ∧ y.cell ∉ x.reads ∧ x.cell ∉ y.reads := by
  obtain ⟨l,r,hl,hr,reads,writes⟩ := free
  cases hl
  cases hr
  have h := writes (ScalarSchedule.key y.cell) List.mem_cons_self
  refine ⟨fun eq => h.2 (by simp [access, eq]), fun mem => h.1 (List.mem_map_of_mem mem), ?_⟩
  exact fun mem => reads (ScalarSchedule.key x.cell) (List.mem_map_of_mem mem) List.mem_cons_self

private def Framed.rebase {a : LinkedUnit} {s t : State w} (x : Framed a s)
    (agree : CellsAgree (· ∈ x.reads) t s) (heap : t.heap = s.heap) : Framed a t :=
  ⟨x.reads,x.cell,x.value,x.threshold, by
    intro obj eq
    obtain ⟨c,mem,h⟩ := x.escape obj eq
    exact ⟨c,mem, by rw [agree c mem]; exact h⟩,
    fun n u cells h => x.step n u (fun c mem => (cells c mem).trans (agree c mem)) (h.trans heap)⟩

private abbrev post {a : LinkedUnit} {s : State w} (x : Framed a s) : State w :=
  {s.assign x.cell x.value with region := 0}

private theorem Framed.ran {a : LinkedUnit} {s : State w} (x : Framed a s) (n : Nat) :
    Machine.runUnits n [a] s = if n < x.threshold then .fuel else .ok () (post x) :=
  MachinePrefix.runCons a [] (x.step n s (.refl _ _) rfl)

private theorem after {a : LinkedUnit} {s : State w} (x : Framed a s) {xs}
    (good : ∀ n t, Machine.runUnits n [a] s = .ok () t → Ready xs t) : Ready xs (post x) :=
  good x.threshold _ (by rw [x.ran, ite_eq_right (Nat.lt_irrefl _)])

theorem bindingSwap {a b : Action} {tail} {s : State w}
    (free : ScheduleFrontier.Independent a.effect b.effect)
    (start : Ready (a :: b :: tail) s) :
    Ready (b :: a :: tail) s ∧ ∀ fuel,
      Machine.runUnits fuel [a.unit,b.unit] s = Machine.runUnits fuel [b.unit,a.unit] s := by
  rw [Ready,ReadyFor] at start
  obtain ⟨l,r,hl,hr,sep⟩ := free
  obtain ⟨x,rfl⟩ := start.1 l hl
  have more := after x start.2
  rw [Ready,ReadyFor] at more
  obtain ⟨y,rfl⟩ := more.1 r hr
  have sep := apart x y ⟨_,_,rfl,rfl,sep⟩
  let y' := y.rebase (t := s) (fun c mem =>
    (s.cellAt_assign_other x.cell x.value c (fun eq => sep.2.2 (eq ▸ mem))).symm) rfl
  let x' := x.rebase (t := post y') (fun c mem =>
    s.cellAt_assign_other y.cell y.value c (fun eq => sep.2.1 (eq ▸ mem))) rfl
  refine ⟨?_, x.commute y' sep⟩
  rw [Ready,ReadyFor]
  refine ⟨fun fx eq => ⟨y', Option.some.inj (eq.symm.trans hr)⟩, ?_⟩
  intro n t done
  rw [y'.ran] at done
  split at done
  · contradiction
  cases done
  rw [ReadyFor]
  refine ⟨fun fx eq => ⟨x', Option.some.inj (eq.symm.trans hl)⟩, ?_⟩
  intro n t done
  rw [x'.ran] at done
  split at done
  · contradiction
  cases done
  have states : post x' = post y := by
    simpa only [post, x', y', Framed.rebase, State.assign] using
      congrArg (fun t : State w => {t with region := 0}) (s.assign_comm x.cell y.cell x.value y.value sep.1).symm
  rw [states]
  exact after y more.2



@[expose] def execute (xs : List Action) := xs.map Action.unit

variable {enabled : Action → State w → Prop}

private theorem move (swap : ExchangeLaw enabled) (a b : Action) (tail : List Action)
    (free : ScheduleFrontier.Independent a.effect b.effect)
    (pre : List Action) {s : State w} (start : ReadyFor enabled (pre ++ a :: b :: tail) s) :
    ReadyFor enabled (pre ++ b :: a :: tail) s ∧ ∀ fuel,
      Machine.runUnits fuel (execute (pre ++ a :: b :: tail)) s =
      Machine.runUnits fuel (execute (pre ++ b :: a :: tail)) s := by
  induction pre generalizing s with
  | nil =>
    obtain ⟨good,comm⟩ := swap free start
    refine ⟨good, fun n => ?_⟩
    change Machine.runUnits n ([a.unit,b.unit] ++ execute tail) s =
      Machine.runUnits n ([b.unit,a.unit] ++ execute tail) s
    rw [append, append, M.bind_apply, M.bind_apply, comm]
  | cons c pre ih =>
    rw [List.cons_append, ReadyFor] at start
    rw [List.cons_append, ReadyFor]
    refine ⟨⟨start.1,fun n t h => (ih (start.2 n t h)).1⟩,fun n => ?_⟩
    change Machine.runUnits n ([c.unit] ++ execute (pre ++ a :: b :: tail)) s =
      Machine.runUnits n ([c.unit] ++ execute (pre ++ b :: a :: tail)) s
    rw [append, append, M.bind_apply, M.bind_apply]
    cases h : Machine.runUnits n [c.unit] s with
    | ok u t => cases u; exact (ih (start.2 n t h)).2 n
    | _ => rfl

/-- The same proof that keeps every action enabled at the new prefix
transfers the full machine result. No runtime inversion enumeration. -/
theorem transfer (swap : ExchangeLaw enabled) {x : ScheduleIndex} (valid : x.check = true) (row : Nat → Action)
    (scan : ScheduleFrontier.scan (fun i => (row i).effect) x.rank {} x.source = true)
    {s : State w} (start : ReadyFor enabled (x.source.map row) s) :
    ∀ fuel, Machine.runUnits fuel (execute (x.source.map row)) s =
      Machine.runUnits fuel (execute (x.target.map row)) s := by
  let P := fun ids : List Nat => ReadyFor enabled (ids.map row) s ∧ ∀ fuel,
    Machine.runUnits fuel (execute (x.source.map row)) s =
      Machine.runUnits fuel (execute (ids.map row)) s
  have cov := ScheduleIndex.coverage valid
  refine (transferOfScan (P := P) cov.perm cov.ordered scan ?_ ⟨start,fun _ => rfl⟩).2
  intro pre i j tail _ free
  simp only [P, List.map_append, List.map_cons]
  rintro ⟨ready, runs⟩
  obtain ⟨good,eq⟩ := move swap (row i) (row j) (tail.map row) free (pre.map row) ready
  exact ⟨good, fun n => (runs n).trans (eq n)⟩

end EsmSplit.Approaches.Operations.MachineExchange
end
