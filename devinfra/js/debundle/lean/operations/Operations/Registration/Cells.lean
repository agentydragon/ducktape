module

public import EsmSplit.CoreJS.Footprint.CellFootprint
public import EsmSplit.CoreJS.Modules.EntryExports
public import EsmSplit.CoreJS.Private.PrivateReplay

@[expose] public section

namespace EsmSplit.Approaches.Operations.RegistrationFrame

open CoreJS
variable {w : World}

/-- A registration that exits early can strand the private write. In
particular the throw carries exactly the original error and all effects,
including callback writes, except for this single cell. -/
def Matched (a : Addr) (v : Val) (early late : Res w Unit) : Prop :=
  early = late ∨ (∀ t, late ≠ .ok () t) ∧ early = PrivateFrame.replay a v late

/-- A stranded write is possible only on abrupt exit. Even a zero-fuel
stop or a violation must match exactly. A patch names the private cells
that account for the difference between the two reached states. -/
def stranded (patch : CellPatch) : Res w Unit → Res w Unit
  | .throw e t => .throw e (patch.apply t)
  | .unknown why t => .unknown why (patch.apply t)
  | r => r

def Corresponds (rows : EntryExports.Bindings) (early late : Res w Unit) : Prop :=
  ∃ patch : CellPatch, patch.Supported (fun a => ∀ name, (name, a) ∉ rows) ∧ early = stranded patch late

variable {rows more : EntryExports.Bindings} {early middle late : Res w Unit}

theorem Corresponds.trans (h : Corresponds rows early middle) (k : Corresponds more middle late)
    (same : rows.Perm more) : Corresponds rows early late := by
  obtain ⟨p, hp, rfl⟩ := h
  obtain ⟨q, hq, rfl⟩ := k
  refine ⟨q ++ p, ?_, ?_⟩
  · intro a mem name
    rcases List.mem_append.mp mem with l | r
    · exact fun hit => hq a l name (same.mem_iff.mp hit)
    · exact hp a r name
  · cases late <;> simp [stranded]

theorem Corresponds.normal (h : Corresponds rows early late) (t : State w) :
    early = .ok () t ↔ late = .ok () t := by
  obtain ⟨_, _, rfl⟩ := h
  cases late <;> simp [stranded]

/-- The public live bindings, heap, host (including handles), and output
survive a throw even when several private initializers were stranded. -/
theorem Corresponds.thrown {e : Val} {s : State w} (h : Corresponds rows (.throw e s) late) :
    ∃ t, late = .throw e t ∧ CellsAgree (fun a => ∃ name, (name, a) ∈ rows) s t ∧
      s.heap = t.heap ∧ s.world = t.world ∧ s.out = t.out := by
  obtain ⟨patch, hidden, eq⟩ := h
  cases late <;> simp only [stranded, Res.throw.injEq, reduceCtorEq] at eq
  all_goals try contradiction
  obtain ⟨rfl, rfl⟩ := eq
  exact ⟨_, rfl, CellPatch.agree_outside hidden (fun a priv ⟨name, mem⟩ => priv name mem) _,
    patch.apply_heap _, patch.apply_world _, patch.apply_out _⟩

/-- A throw after the initializer is distinguishable even if no closure
could read it. Missing bindings, other errors and stops do not count. -/
def atThrow (cell : Addr) (err : Val) : Res w Unit → Option (Option Val)
  | .throw e t => if e = err then (t.cellAt cell).map (·.value) else none
  | _ => none

end EsmSplit.Approaches.Operations.RegistrationFrame

end
