module

public import EsmSplit.CoreJS.TerminalInitializer

@[expose] public section

/-! Compose checked extractions through the actual linked intermediate
program. Successful and exact outcomes clear each private row, newest first.
Uncaught exceptions and model stops continue to compare raw host observations. -/

namespace CoreJS

/-- Erase exactly the selected rows of every stateful result. The order is
the reverse of the chain's extraction order. -/
def Res.eraseRows (result : Res w α) (rows : List Nat) : Res w α :=
  rows.foldl (fun result q => result.put q #[] #[]) result

@[simp] theorem Res.eraseRows_fuel {w : World} {α : Type} (rows : List Nat) :
    (Res.fuel : Res w α).eraseRows rows = .fuel := by
  induction rows with
  | nil => rfl
  | cons q rest ih => exact ih

end CoreJS

namespace CoreJS.InitializerCallBody

open LinkedBehavior

def EndsWithoutRows (w : World) (display : Display) (p : Program) (rows : List Nat)
    (result : Res w Unit) : Prop :=
  ∃ fuel, (runProgram w display fuel p).eraseRows rows = result ∧ result ≠ .fuel

/-- Applying a leaf proof first clears the latest row. Then the preceding
projection compares the resulting full intermediate state. -/
theorem CheckedInitializer.endsWithoutRows {current candidate : Program}
    {originalModules : List String} {q : Nat}
    (extraction : CheckedInitializer current candidate originalModules q)
    (rows : List Nat) (w : World) (display : Display) (result : Res w Unit) :
    EndsWithoutRows w display current rows result ↔
      EndsWithoutRows w display candidate (q :: rows) result := by
  constructor
  · rintro ⟨fuel, same, finite⟩
    have done : runProgram w display fuel current ≠ .fuel := fun exhausted =>
      finite (same.symm.trans (by simp [exhausted]))
    obtain ⟨fuel', erased, _⟩ :=
      (extraction.ends w display (runProgram w display fuel current)).mp ⟨fuel, rfl, done⟩
    exact ⟨fuel', (congrArg (fun run => run.eraseRows rows) erased).trans same, finite⟩
  · rintro ⟨fuel, same, finite⟩
    let mid := (runProgram w display fuel candidate).put q #[] #[]
    have same' : mid.eraseRows rows = result := same
    have done : mid ≠ .fuel := fun exhausted => finite (same'.symm.trans (by simp [exhausted]))
    obtain ⟨fuel', ran, _⟩ := (extraction.ends w display mid).mpr ⟨fuel, rfl, done⟩
    exact ⟨fuel', (congrArg (fun run => run.eraseRows rows) ran).trans same', finite⟩

/-- A layout followed by a sequence of checked initializer extractions. The
row list describes the final candidate alone. The source still observes its
complete successful state and ordinary throws and stops. -/
structure InitializerChain (strength : Strength) (worlds : World → Prop)
    (source current : Program) (rows : List Nat) : Prop where
  normal : ∀ w, worlds w → ∀ display final,
    Ends w display source (.ok () final) ↔ EndsWithoutRows w display current rows (.ok () final)
  throws : ThrowEquivalent worlds source current
  stops : strength ≠ .endings → StopEquivalent worlds source current
  exactResults : strength = .allOutcomes → ∀ w, worlds w → ∀ display result,
    Ends w display source result ↔ EndsWithoutRows w display current rows result

/-- Start without a projection, using the layout's existing world guard and
strength. -/
theorem InitializerChain.ofLayout {strength : Strength} {worlds : World → Prop}
    {source current : Program} (layout : strength.Holds worlds source current) :
    InitializerChain strength worlds source current [] where
  normal := layout.preserves.1
  throws := layout.preserves.2
  stops stopsKnown := by
    cases strength with
    | allOutcomes => exact stopEquivalent_of_runs layout
    | upToStop => exact layout.2
    | endings => exact False.elim (stopsKnown rfl)
  exactResults exactKnown w hw display result := by
    subst strength
    change Ends w display source result ↔ Ends w display current result
    unfold Ends
    simp only [layout w hw display]

/-- The exact intermediate program is shared by the existing chain and the
next checked site. The original world guard and strength stay in force. -/
theorem InitializerChain.add {strength : Strength} {worlds : World → Prop}
    {source current candidate : Program} {rows : List Nat} {originalModules : List String} {q : Nat}
    (prior : InitializerChain strength worlds source current rows)
    (next : CheckedInitializer current candidate originalModules q) :
    InitializerChain strength worlds source candidate (q :: rows) where
  normal w hw display final :=
    (prior.normal w hw display final).trans (next.endsWithoutRows rows w display (.ok () final))
  throws w hw display v out world view :=
    (prior.throws w hw display v out world view).trans (next.throws worlds w hw display v out world view)
  stops known := (prior.stops known).trans (next.stops worlds)
  exactResults known w hw display result :=
    (prior.exactResults known w hw display result).trans (next.endsWithoutRows rows w display result)

/-- The existing single-site guarantee has the same meaning as a singleton
chain. -/
theorem singletonChain_iff {strength : Strength} {worlds : World → Prop}
    {source candidate : Program} {q : Nat} :
    InitializerChain strength worlds source candidate [q] ↔
      TerminalGuarantee strength worlds source candidate q :=
  ⟨fun h => ⟨h.normal, h.throws, h.stops, h.exactResults⟩,
    fun h => ⟨h.normal, h.throws, h.stops, h.exactResults⟩⟩

/-- Export cells compose through the same intermediate linker state. The
captured public module list is fixed across the chain. -/
theorem PreservesOriginalExports.trans {source current candidate : Program}
    {originalModules : List String}
    (prior : PreservesOriginalExports source current originalModules)
    (next : PreservesOriginalExports current candidate originalModules)
    (link : CheckedLink current World.probe []) :
    PreservesOriginalExports source candidate originalModules := by
  intro w display before after name hPublic
  let middle := link.forWorld w display
  obtain ⟨a, b, first, intermediate, ab⟩ := prior before middle name hPublic
  obtain ⟨b', c, intermediate', last, bc⟩ := next middle after name hPublic
  have equal : b = b' := Except.ok.inj (intermediate.symm.trans intermediate')
  subst b'
  exact ⟨a, c, first, last, ab.trans bc⟩

end CoreJS.InitializerCallBody
