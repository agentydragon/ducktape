module

public import CoreJS.Modules.EntryExports
public import CoreJS.Modules.ProgramLink

@[expose] public section

/-! Facts about the real linker output, including the live addresses of entry
exports. They depend only on linking and can be used before choosing how to
execute the linked units. -/

namespace CoreJS.LinkedBehavior

def readExports (p : Program) (r : Res W (List (Module × Env))) :
    Option (List (Name × Addr)) :=
  match r with
  | .ok linked _ => (EntryExports.resolve p.entry linked).toOption
  | _ => none

/-- The entry's public names and the live cells the real linker binds them to. Linking never reads the
presentation, so the empty one stands for all. -/
def exports (W : World) (p : Program) : Option (List (Name × Addr)) :=
  readExports p (link p (initialState W p.regions []))

def SameExports (source candidate : Program) : Prop :=
  ∀ W, ∃ a b, exports W source = some a ∧ exports W candidate = some b ∧ a.Perm b

def entryCell (W : World) (p : Program) (name : Name) : Option Addr :=
  (exports W p).bind (·.lookup name)

theorem exports_unique {W p cells} (ok : exports W p = some cells) :
    (cells.map Prod.fst).Nodup := by
  unfold exports readExports at ok
  split at ok
  · rename_i linked _ _
    cases h : EntryExports.resolve p.entry linked with
    | error => simp [h, Except.toOption] at ok
    | ok xs =>
      simp [h, Except.toOption] at ok
      exact ok ▸ EntryExports.resolve_unique h
  · contradiction

theorem SameExports.entryCell_eq {source candidate} (same : SameExports source candidate)
    (W : World) : entryCell W source = entryCell W candidate := by
  obtain ⟨a, b, ha, hb, perm⟩ := same W
  funext name
  unfold entryCell
  rw [ha, hb]
  exact EntryExports.lookup_eq_of_perm perm (exports_unique ha) name

def compareExports : Option (List (Name × Addr)) → Option (List (Name × Addr)) → Bool
  | some a, some b => decide (a.Perm b)
  | _, _ => false

def exportsMatch (W : World) (source candidate : Program) : Bool :=
  compareExports (exports W source) (exports W candidate)

theorem sameExports_of_match {source candidate : Program}
    (h : ∀ W, exportsMatch W source candidate = true) : SameExports source candidate := by
  intro W
  have yes := h W
  change compareExports (exports W source) (exports W candidate) = true at yes
  cases a : exports W source <;> cases b : exports W candidate <;>
    simp [a, b, compareExports] at yes
  exact ⟨_, _, rfl, rfl, yes⟩

/-- A successful link under presentation `display`, together with the resulting scopes and initial execution
state. -/
structure CheckedLink (p : Program) (w : World) (display : Display) where
  linked : List (Module × Env)
  ready : State w
  equation : link p (initialState w p.regions display) = .ok linked ready

private theorem inRegion_root {id : Nat} {m : M w α} {s t : State w}
    (h : inRegion id m s = .ok a t) : t.region = 0 := by
  obtain ⟨_, _, rfl⟩ := inRegion_ok_state h
  rfl

private theorem declareTops_root {tops} {s t : State w} (root : s.region = 0)
    (h : declareTops tops s = .ok frames t) : t.region = 0 := by
  induction tops generalizing frames s t with
  | nil => cases h; exact root
  | cons row rest ih =>
    obtain ⟨id, stmt⟩ := row
    unfold declareTops at h
    obtain ⟨_, _, declared, rest⟩ := bind_ok h
    obtain ⟨_, _, tail, done⟩ := bind_ok rest
    cases done
    exact ih (inRegion_root declared) tail

private theorem initFunctions_root {us} {s t : State w} (root : s.region = 0)
    (h : initFunctions us s = .ok () t) : t.region = 0 := by
  induction us generalizing s t with
  | nil => cases h; exact root
  | cons u us ih =>
    obtain ⟨_, _, head, tail⟩ := bind_ok h
    apply ih _ tail
    unfold initFunction at head
    split at head <;> first | exact inRegion_root head | cases head; exact root

/-- A successful link hands execution a state in the root allocation region.
Declarations and hoisted functions return there after allocating in their own regions. -/
theorem CheckedLink.ready_root (l : CheckedLink p w d) : l.ready.region = 0 := by
  have run := l.equation
  unfold link linkUsingScopes at run
  obtain ⟨_, _, ids, run⟩ := bind_ok run
  unfold checkIdentities at ids
  split at ids <;> cases ids
  obtain ⟨frames, allocated, declared, run⟩ := bind_ok run
  obtain ⟨_, afterScopes, scopes, run⟩ := bind_ok run
  have unchanged : afterScopes = allocated := by
    cases found : p.scopes frames p.loaded with
    | ok envs =>
      simp only [found, lift, pure, Res.ok.injEq] at scopes
      exact scopes.2.symm
    | error err =>
      cases err <;> simp [found, lift, resourceLimit, unknown, throwErr, throwVal] at scopes
  obtain ⟨_, final, initialized, done⟩ := bind_ok run
  have ready : final = l.ready := (Res.ok.inj done).2
  rw [← ready]
  apply initFunctions_root _ initialized
  rw [unchanged]
  exact declareTops_root rfl declared

/-- Match public names and live cells using previously checked linker output. -/
def exportsMatchFrom {w : World} {display : Display} {source candidate : Program}
    (before : CheckedLink source w display) (after : CheckedLink candidate w display) : Bool :=
  compareExports (EntryExports.resolve source.entry before.linked).toOption
    (EntryExports.resolve candidate.entry after.linked).toOption

theorem exportsMatch_from_checked {w : World} {source candidate : Program}
    (before : CheckedLink source w []) (after : CheckedLink candidate w []) :
    exportsMatch w source candidate = exportsMatchFrom before after := by
  unfold exportsMatch exports
  rw [before.equation, after.equation]
  rfl

end CoreJS.LinkedBehavior

end
