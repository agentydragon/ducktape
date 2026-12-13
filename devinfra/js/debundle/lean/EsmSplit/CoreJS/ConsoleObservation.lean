module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.Runtime.Web.Startup

@[expose] public section

namespace CoreJS.Console

variable {W : World} {s t : State W}

/-- Removing the inspection evidence must recover exactly the arguments,
including multiplicities and the position of each primitive among references. -/
def argument : ConsoleSlot → WVal
  | .scalar p => .prim p
  | .reference k .. => .handle k

def Evidence (s : State W) : ConsoleSlot → Prop
  | .scalar _ => True
  | .reference k array data =>
    ∃ a o, s.world.handed[k]? = some a ∧ s.objAt a = some o ∧
      Reachable s [] (.obj a) ∧ array = o.array ∧ fields o = some data

private theorem slot_ok {v : WVal} {x : ConsoleSlot} (h : slot s v = some x) :
    argument x = v ∧ Evidence s x := by
  cases v with
  | prim p => simp [slot] at h; subst x; exact ⟨rfl, trivial⟩
  | handle k =>
    cases ha : s.world.handed[k]? with
    | none => simp [slot, ha] at h
    | some a =>
      cases ho : s.objAt a with
      | none => simp [slot, ha, ho] at h
      | some o =>
        cases hd : fields o with
        | none => simp [slot, ha, ho, hd] at h
        | some data =>
          simp [slot, ha, ho, hd] at h
          subst x
          exact ⟨rfl, a, o, ha, ho, .handed (Array.mem_of_getElem? ha), rfl, hd⟩
  | _ => simp [slot] at h

private theorem ordered {args : List WVal} {xs : List ConsoleSlot}
    (h : args.mapM (slot s) = some xs) :
    xs.map argument = args ∧ ∀ x ∈ xs, Evidence s x := by
  induction args generalizing xs with
  | nil => simp at h; subst xs; simp
  | cons v vs ih =>
    rw [List.mapM_cons] at h
    cases hv : slot s v with
    | none => simp [hv] at h
    | some x =>
      cases ht : vs.mapM (slot s) with
      | none => simp [hv, ht] at h
      | some tail =>
        simp [hv, ht] at h
        subst xs
        obtain ⟨eq, head⟩ := slot_ok hv
        obtain ⟨rest, evidence⟩ := ih ht
        exact ⟨by simp [eq, rest], by simpa using And.intro head evidence⟩

theorem observe_ok {args : List WVal} {reply : Told}
    (h : observe args s = .ok reply t) :
    t = s ∧ ∃ xs, reply = .console xs ∧ xs.map argument = args ∧ ∀ x ∈ xs, Evidence s x := by
  unfold observe at h
  split at h
  · next xs captured =>
      cases h
      refine ⟨rfl, xs, rfl, ordered ?_⟩
      unfold capture at captured
      split at captured
      · split at captured
        · contradiction
        · exact captured
      · exact captured
  · contradiction

/-- A final live view follows the retained handle, never the saved fields. -/
def live (s : State W) (k : Nat) : Option (Addr × Obj) := do
  let a ← s.world.handed[k]?
  return (a, ← s.objAt a)

theorem live_reachable {k a o} (h : live s k = some (a, o)) :
    Reachable s [] (.obj a) ∧ ∀ n ∈ o.nodes, Reachable s [] n := by
  cases lookup : s.world.handed[k]? with
  | none => simp [live, lookup] at h
  | some b =>
    cases row : s.objAt b with
    | none => simp [live, lookup, row] at h
    | some obj =>
      simp [live, lookup, row] at h
      obtain ⟨rfl, rfl⟩ := h
      have root : Reachable s [] (.obj b) := .handed (Array.mem_of_getElem? lookup)
      exact ⟨root, fun _ member => .edge root (.obj row member)⟩

/-- The Window identity premises are separate from the observer configuration. -/
def window (config : Startup.Config) : World :=
  HostPremises.windowStartup.specialize (Startup.world {config with observeConsole := true})

/-- Stable Window identities and types do not imply an effect-free logger.
Even a world that throws for every direct log can satisfy all these reads. -/
theorem identities_allow_throw :
    ∃ w : World, HostPremises.windowStartup.Satisfied w ∧
      ∀ args st, w.talk (.host WebName.consoleLog (.host "console") args false) st =
        (.throw (.error .range "replacement"), st) := by
  let replacement : World := { Startup.world {} with
    talk := fun _ st => (.throw (.error .range "replacement"), st) }
  exact ⟨_, HostPremises.windowStartup.satisfied_specialize replacement, fun _ _ => rfl⟩

/-- Final coverage is checked independently of call-time fields. A write
can change the row or add a new outgoing edge after the log. -/
def retained {config : Startup.Config} (s : State (window config)) : Bool :=
  s.world.state.console.all fun call => call.all fun
    | .scalar _ => true
    | .reference k .. => (live s k).isSome

theorem retained_ok {config : Startup.Config} {final : State (window config)}
    (checked : retained final) {call k array data}
    (logged : call ∈ final.world.state.console) (member : .reference k array data ∈ call) :
    ∃ a o, live final k = some (a, o) ∧ Reachable final [] (.obj a) ∧
      ∀ n ∈ o.nodes, Reachable final [] n := by
  have valid : (live final k).isSome :=
    List.all_eq_true.mp (Array.all_eq_true_iff_forall_mem.mp checked call logged) _ member
  obtain ⟨⟨a, o⟩, h⟩ := Option.isSome_iff_exists.mp valid
  exact ⟨a, o, h, live_reachable h⟩

/-- The normal source and candidate agree on each complete event and
on every later inspection of a retained handle, including new edges. -/
theorem transfer {source candidate : Program} {worlds : World → Prop}
    (proof : LinkedBehavior.ScheduleEquivalent .allOutcomes worlds source candidate)
    {config : Startup.Config} {display : Display} {fuel : Nat}
    (admitted : worlds (window config))
    {before : State (window config)}
    (original : runProgram (window config) display fuel source = .ok () before) :
    ∃ after, runProgram (window config) display fuel candidate = .ok () after ∧
    before.world.state.console = after.world.state.console ∧
    retained before = retained after ∧
    (∀ k, live before k = live after k) ∧
    (∀ n, Reachable before [] n ↔ Reachable after [] n) := by
  exact ⟨before, (proof _ admitted display fuel).symm.trans original, rfl, rfl, fun _ => rfl, fun _ => Iff.rfl⟩

end CoreJS.Console

end
