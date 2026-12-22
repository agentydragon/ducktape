module

public import Operations.Machine.Outer.Basic
public import Operations.Ordered.Execution
public import EsmSplit.CoreJS.Modules.OrderedLinks

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink OrderedMachine

variable {w : World} {d : Display} {p q : Program}

/-- Zero and one tick cannot reach an outer hook. Keep the full rows there:
even a hoisted declaration can consume the entire budget. -/
def schedule (dispatch : Nat → Call w) (fuel : Nat) (l : CheckedLink p w d) : Res w Unit :=
  if fuel < 2 then Machine.runUnits fuel (unitsOf l.linked) l.ready
  else run dispatch fuel (executableUnits l) l.ready

/-- The machine scope check is needed only to restore the original
environments from the captured rows. -/
theorem schedule_machine (l : CheckedLink p w d) (fuel : Nat) (root : l.ready.region = 0)
    (ok : compatible (executableUnits l) (active l) = true) :
    schedule Machine.call fuel l = Machine.runUnits fuel (unitsOf l.linked) l.ready := by
  unfold schedule
  split
  · rfl
  · obtain ⟨n, rfl⟩ : ∃ n, fuel = n+2 := ⟨fuel-2, by omega⟩
    rw [run_machine, filter_inert n (unitsOf l.linked) l.ready root]
    exact congrFun (runTwo (captured (active l)) ok n) l.ready

theorem aligned (links : OrderedLinks p q) (l : CheckedLink p w d) (r : CheckedLink q w d) :
    executableUnits l = executableUnits r ∧ l.ready = r.ready := by
  obtain ⟨pair, ready, _, _, same, _⟩ := links
  rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)]
  exact ⟨OrderedRegion.sameUnits_capture same, congrArg (linkState w d) ready⟩

theorem ordered (links : OrderedLinks p q) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (dispatch : Nat → Call w) (fuel : Nat)
    (start : fuel = 1 → sameStart (unitsOf l.linked) (unitsOf r.linked) = true) :
    schedule dispatch fuel l = schedule dispatch fuel r := by
  obtain ⟨rows, state⟩ := aligned links l r
  unfold schedule
  split
  · rename_i small
    obtain ⟨pair, _, _, empty, _, _⟩ := links
    rw [state]
    apply runUnits_small fuel small _ start
    rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)]
    exact empty
  · rw [rows, state]

structure Pending where
  id : Nat
  site : CallSite
  spare : Nat
  rest : List LinkedUnit

variable {dispatch : Nat → Call w} {fuel : Nat} {a : Pending} {t : State w}

def Pending.continueWith (a : Pending) (dispatch : Nat → Call w) (fuel : Nat)
    (reply : M w Val) : M w Unit := do
  let _ ← a.site.resume a.spare reply
  modifyState fun s => { s with region := 0 }
  run dispatch fuel a.rest

def Pending.invoke (a : Pending) (dispatch : Nat → Call w) (fuel : Nat) : M w Unit :=
  a.continueWith dispatch fuel (dispatch a.spare a.site.callee .undef a.site.args)

/-- With enough remaining ticks there is no loss in replacing the
two machine frames by their effect. A throw, stop or failed assignment
skips both region reset and the rest of the program. -/
theorem Pending.reply (enough : 3 ≤ a.spare) (m : M w Val) :
    a.continueWith dispatch fuel m = (do
      let v ← m
      let _ ← a.site.use.accept v
      modifyState fun s => { s with region := 0 }
      run dispatch fuel a.rest) := by
  obtain ⟨n, eq⟩ : ∃ n, a.spare = n+3 := ⟨a.spare-3, by omega⟩
  simp only [continueWith, eq, CallSite.resume_eq, bind_assoc]

theorem Pending.raised (enough : 3 ≤ a.spare) {m : M w Val} {v : Val} {s : State w}
    (raised : m t = .throw v s) :
    a.continueWith dispatch fuel m t = .throw v s := by
  rw [Pending.reply enough, M.bind_apply, raised]

/-- A normal prefix may contain any number of earlier calls. Keep the
actual state after their effects and the complete continuation. -/
def Hit (dispatch : Nat → Call w) (fuel : Nat) (l : CheckedLink p w d)
    (a : Pending) (t : State w) : Prop :=
  2 ≤ fuel ∧ ∃ pre stmt env s,
    executableUnits l = pre ++ (a.id, stmt, env) :: a.rest ∧
    run dispatch fuel pre l.ready = .ok () s ∧
    inspectStmt fuel env stmt { s with region := a.id + 1 } = .atCall a.site a.spare t

variable {l : CheckedLink p w d}

theorem Hit.transfer (links : OrderedLinks p q) (r : CheckedLink q w d)
    (hit : Hit dispatch fuel l a t) : Hit dispatch fuel r a t := by
  obtain ⟨rows, state⟩ := aligned links l r
  unfold Hit at *
  rwa [← rows, ← state]

theorem Hit.factor (hit : Hit dispatch fuel l a t) :
    schedule dispatch fuel l = a.invoke dispatch fuel t := by
  obtain ⟨bound, pre, stmt, env, s, cut, ran, found⟩ := hit
  rw [schedule, ite_eq_right (by omega), cut, append, M.bind_apply, ran]
  change run dispatch fuel ((a.id, stmt, env) :: a.rest) s = _
  rw [run, M.bind_apply, inRegion_result]
  unfold exec
  rw [found]
  simp only [Split.run, Pending.invoke, Pending.continueWith, M.bind_apply, modifyState]
  cases a.site.resume a.spare (dispatch a.spare a.site.callee .undef a.site.args) t <;> rfl

theorem Hit.machine (hit : Hit Machine.call fuel l a t) (root : l.ready.region = 0)
    (ok : compatible (executableUnits l) (active l) = true) :
    Machine.runUnits fuel (unitsOf l.linked) l.ready = a.invoke Machine.call fuel t :=
  (schedule_machine l fuel root ok).symm.trans hit.factor

end EsmSplit.Approaches.Operations.MachineOuter

end
