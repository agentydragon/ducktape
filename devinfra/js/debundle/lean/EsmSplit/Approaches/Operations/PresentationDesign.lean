import EsmSplit.CoreJS.ThrowEquivalent

/-!
# Design draft: binding identities and a presentation parameter

**Statements only.** Nothing here is wired into the evaluator, the lowering or
the operations CLI, and no proof test lists this module. The evaluator is
abstract (`PresentedSemantics`), so what would need the identity-named
evaluator is a structure field (an obligation of a landing step), not a
theorem; `rules_lean` compiles with `--error=hasSorry`, so there are no
`sorry` stubs. The theorems below are the composition, which already goes
through against the abstract interface. Sizing and landing order:
`approaches/operations/plans/binding_identities.md`.

The design:

* Scope analysis gives every binding an identity (`Ident`). CoreJS scoping,
  environments, closures and heap code use identities only.
* A presentation (`Presentation`) maps identities to display names. The
  semantics consults it only where JavaScript exposes a binding's spelling:
  `SetFunctionName` (`.name` of declarations, self-named expressions and
  anonymous definitions named by their binding) and engine error text
  (`readVar`/`writeVar`).
* A rename changes only the presentation. `rename_run` is then exact equality
  of the existing outcome notion, by construction.
* Equality with the unrenamed input is a separate premise about the input
  (`DisplayIndependent`): its behavior does not depend on display names.
-/

namespace CoreJS.Presentation

open CoreJS CoreJS.LinkedBehavior

/-! ## Identities and display names -/

/-- Model-only bindings that no source text spells. Today they are reserved
`Name` strings (`newTargetName`, `derivedReceiverName`, `"arguments"`, a
conditional `super` choice). -/
inductive Internal where
  | arguments
  | newTarget
  | derivedReceiver
  /-- The saved branch of a conditional `super(...)` (`SuperCall.conditional`). -/
  | superChoice (unit index : Nat)
  /-- The template object of a tagged template site (`LinkedInput.installTemplates`). -/
  | templateSite (unit index : Nat)
  deriving DecidableEq, Repr

/-- A binding's identity, assigned by scope analysis and independent of its
spelling. Identities are relative to the *original* source, so a move, a
rename and a reparse of the published output assign the same ones: the
printer keeps unit boundaries, and the binder numbering restarts per unit. -/
inductive Ident where
  /-- The `binder`-th binding (source order) declared in graph-wide source
  unit `unit`, at any nesting depth. A module-scope declaration is one of these. -/
  | declared (unit binder : Nat)
  /-- The local binding of the `index`-th import specifier of original module `module`. -/
  | imported (module : String) (index : Nat)
  | internal (role : Internal)
  /-- A reference that resolves to no binding: a global, kept by its spelling. -/
  | unresolved (spelling : String)
  deriving DecidableEq, Repr

/-- The name `SetFunctionName` gives a function or class. -/
inductive DisplayName where
  /-- Derived from a binding: a declaration, a self-named expression, or an
  anonymous definition named by the binding it initializes or is assigned to. -/
  | binding (id : Ident)
  /-- Fixed by the text, never by a binding: property keys (`"get x"`),
  `"default"`, an anonymous definition with no target (`""`). -/
  | fixed (text : String)
  deriving DecidableEq, Repr

/-- Engine error text. The model never lets a program inspect it (inspection
ends `unknown`), so it reaches outcomes only inside a thrown `Val.error`. In the
identity evaluator the thrown value carries this structured message, and a
presentation renders it only for diagnostics. -/
inductive EngineMessage where
  | notDefined (x : Ident)
  | uninitialized (x : Ident)
  | fixed (text : String)
  deriving DecidableEq, Repr

/-- What JavaScript exposes of the program's spelling. Extension points (not
wired): source locations, stack strings (the constant read of
`SharedStackString.SharedRead`), and `Function.prototype.toString` source text.
Each would be a further field consulted at its one exposure site. -/
structure Presentation where
  binding : Ident → String

def Internal.spelling : Internal → String
  | .arguments => "arguments"
  | .newTarget => ":new-target"
  | .derivedReceiver => ":derived-this"
  | .superChoice unit index => s!":super-choice:{unit}:{index}"
  | .templateSite unit index => s!":template:{unit}:{index}"

/-- A presentation may choose names for source bindings only. -/
def Presentation.Admissible (p : Presentation) : Prop :=
  (∀ s, p.binding (.unresolved s) = s) ∧ ∀ r, p.binding (.internal r) = r.spelling

def Presentation.displayName (p : Presentation) : DisplayName → String
  | .binding id => p.binding id
  | .fixed text => text

def Presentation.message (p : Presentation) : EngineMessage → String
  | .notDefined x => s!"{p.binding x} is not defined"
  | .uninitialized x => s!"cannot access '{p.binding x}' before initialization"
  | .fixed text => text

/-! ## The presentation-parameterized semantics

`run d w n P` is the identity evaluator's `runProgram w n P` with presentation
`d`. Recommended placement (see the sizing report): the heap stores a
`DisplayName`, not its rendering, so linking and every linked-state comparison
are presentation-free; `d` is consulted only when a program reads such a
property. Exports are presentation-free: public names are strings, the cells
are addresses. -/
class PresentedSemantics where
  Program : Type
  run : Presentation → (w : World) → Nat → Program → Res w Unit
  exports : (w : World) → Program → Option (List (String × Addr))

variable {S : PresentedSemantics}

/-- A program as published: identity-named CoreJS and its presentation. -/
structure Presented (S : PresentedSemantics) where
  program : S.Program
  presentation : Presentation

def Presented.run (X : Presented S) (w : World) (n : Nat) : Res w Unit :=
  S.run X.presentation w n X.program

/-! ## The outcome notion, over any pair of runs

These restate `NormalEquivalent`, `ThrowEquivalent` and `Preserves`
(`ThrowEquivalent.lean`) for runs given as functions, so that the two sides may
use different presentations. -/

abbrev Runs :=
  (w : World) → Nat → Res w Unit

def RunsNormal (a b : Runs) : Prop :=
  ∀ w (final : State w), (∃ n, a w n = .ok () final) ↔ (∃ n, b w n = .ok () final)

def RunThrows (r : Runs) (w : World) (v : Val) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ n t, r w n = .throw v t ∧ t.out = out ∧ t.world = world ∧ View t v = view

def RunsThrow (a b : Runs) : Prop :=
  ∀ w v out (world : Host w) view, RunThrows a w v out world view ↔ RunThrows b w v out world view

/-- The same normal outcomes and the same uncaught exceptions, as `Preserves (fun _ => True)`. -/
def RunsPreserve (a b : Runs) : Prop :=
  RunsNormal a b ∧ RunsThrow a b

theorem RunsPreserve.refl (a : Runs) : RunsPreserve a a :=
  ⟨fun _ _ => Iff.rfl, fun _ _ _ _ _ => Iff.rfl⟩

theorem RunsPreserve.trans {a b c : Runs} (ab : RunsPreserve a b) (bc : RunsPreserve b c) :
    RunsPreserve a c :=
  ⟨fun w f => (ab.1 w f).trans (bc.1 w f), fun w v o h x => (ab.2 w v o h x).trans (bc.2 w v o h x)⟩

theorem RunsPreserve.symm {a b : Runs} (ab : RunsPreserve a b) : RunsPreserve b a :=
  ⟨fun w f => (ab.1 w f).symm, fun w v o h x => (ab.2 w v o h x).symm⟩

/-- `a` and `b` agree under presentation `d`. -/
def PreservesIn (d : Presentation) (a b : S.Program) : Prop :=
  RunsPreserve (fun w n => S.run d w n a) (fun w n => S.run d w n b)

/-- As `LinkedBehavior.SameExports`: the same public names, bound to the same live cells. -/
def SameExportsIn (a b : S.Program) : Prop :=
  ∀ w, ∃ x y, S.exports w a = some x ∧ S.exports w b = some y ∧ x.Perm y

theorem SameExportsIn.trans {a b c : S.Program} (ab : SameExportsIn a b) (bc : SameExportsIn b c) :
    SameExportsIn a c := by
  intro w
  obtain ⟨x, y, ha, hb, xy⟩ := ab w
  obtain ⟨y', z, hb', hc, yz⟩ := bc w
  rw [hb] at hb'
  cases hb'
  exact ⟨x, z, ha, hc, xy.trans yz⟩

/-! ## Renames -/

/-- Give binding `target` the display name `display`. -/
structure Rename where
  target : Ident
  display : String
  deriving DecidableEq, Repr

def Rename.apply (r : Rename) (p : Presentation) : Presentation where
  binding i := if i = r.target then r.display else p.binding i

def Presented.rename (X : Presented S) (r : Rename) : Presented S :=
  { X with presentation := r.apply X.presentation }

/-- **The rename theorem.** A rename changes only the presentation, so the
renamed program runs exactly as the original program under the updated
presentation: equality of results at every world and fuel, no premise. Its
content is in the representation: the reparsed output must lower to
`X.rename r` (`checkOutput_sound`), and the evaluator must consult the
presentation only at the exposure sites. -/
theorem rename_run (X : Presented S) (r : Rename) (w : World) (n : Nat) :
    (X.rename r).run w n = S.run (r.apply X.presentation) w n X.program :=
  rfl

/-- Strict-mode module code reserves these in addition to the keywords. -/
def reservedWords : List String :=
  ["await", "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete", "do",
    "else", "enum", "export", "extends", "false", "finally", "for", "function", "if", "import", "in",
    "instanceof", "new", "null", "return", "super", "switch", "this", "throw", "true", "try", "typeof",
    "var", "void", "while", "with", "yield", "let", "static", "implements", "interface", "package",
    "private", "protected", "public", "eval", "arguments"]

/-- An ASCII `BindingIdentifier` of module code. TODO: Unicode `ID_Start` and
`ID_Continue`, and `\u` escapes, which the frontend would have to check. -/
def validBindingName (s : String) : Bool :=
  match s.toList with
  | [] => false
  | c :: cs =>
    (c.isAlpha || c == '$' || c == '_') && cs.all (fun c => c.isAlphanum || c == '$' || c == '_') &&
      !reservedWords.contains s

/-- A reference site as the printer sees it: the binding it means and the
bindings visible there, innermost first, by identity. Globals the site can
mean are `.unresolved` entries. -/
structure Site where
  target : Ident
  visible : List Ident

/-- **Printable presentation (printer-side).** Printing every site with `p`
and resolving the text again finds the same binding: no capture, no
shadowing of a global the module reads. In the model identities cannot be
captured, so this is not a semantic precondition; violating it makes the
reparse check (`checkOutput_sound`) refuse. Checking it before printing only
improves the refusal message. -/
def Printable (p : Presentation) (sites : List Site) : Prop :=
  ∀ site ∈ sites, (site.visible.find? fun i => p.binding i = p.binding site.target) = some site.target

/-- The preconditions a rename still has. `moduleScope` lists the
module-scope declarations of current modules; `scopes` the identities declared
together in one scope (a duplicate lexical name is a SyntaxError); `exported`
the generated inter-module export names per module, as identities. Public
names of original modules are strings outside the presentation and stay fixed:
the printer writes `export { newName as publicName }`. -/
structure RenameAdmissible (p : Presentation) (r : Rename) (moduleScope : List Ident)
    (scopes exported : List (List Ident)) (sites : List Site) : Prop where
  valid : validBindingName r.display = true
  declared : r.target ∈ moduleScope
  distinctInScope : ∀ scope ∈ scopes, r.target ∈ scope →
    ∀ i ∈ scope, i ≠ r.target → p.binding i ≠ r.display
  distinctExports : ∀ names ∈ exported, r.target ∈ names →
    ∀ i ∈ names, i ≠ r.target → p.binding i ≠ r.display
  printable : Printable (r.apply p) sites

/-! ## Output check -/

/-- The frontend's view of a published tree: reparse, resolve, and lower to
identities and the presentation the text spells. -/
structure Frontend (S : PresentedSemantics) where
  Output : Type
  lower : Output → Except String (Presented S)

def Frontend.checkOutput [DecidableEq S.Program] (F : Frontend S) (out : F.Output) (X : Presented S) :
    Except String Unit :=
  match F.lower out with
  | .ok Y =>
    if Y.program = X.program then
      -- Presentations are functions; the implementation compares them on the identities the output declares.
      pure ()
    else throw "reparsed output does not lower to the constructed program"
  | .error why => throw why

/-- The published text lowers to the constructed program. Equality of the
presentation on the identities the output spells is the remaining part of the
check, to be stated with the concrete table type. -/
theorem checkOutput_sound [DecidableEq S.Program] (F : Frontend S) {out : F.Output} {X : Presented S}
    (h : F.checkOutput out X = .ok ()) : ∃ Y, F.lower out = .ok Y ∧ Y.program = X.program := by
  unfold Frontend.checkOutput at h
  split at h
  · rename_i Y lowered
    split at h
    · exact ⟨Y, lowered, by assumption⟩
    · cases h
  · cases h

/-! ## The operation state -/

/-- **Operation-state invariant.** The current program agrees with the
baseline under *every* presentation, and has its public exports.

An invariant under the current presentation alone would not survive a
rename: equivalence under `d` says nothing about `d'`. Every move proof is
presentation-uniform once the evaluator is (the heap holds `DisplayName`s,
`d` is a parameter), so moves can supply the uniform form. -/
structure ProvenPresented (S : PresentedSemantics) where
  baseline : S.Program
  /-- What the input spells. -/
  input : Presentation
  program : S.Program
  /-- What the output will spell. -/
  current : Presentation
  uniform : ∀ d, PreservesIn d baseline program
  sameExports : SameExportsIn baseline program

def ProvenPresented.initial (P : S.Program) (d : Presentation) (exports : ∃ x, ∀ w, S.exports w P = some x) :
    ProvenPresented S where
  baseline := P
  input := d
  program := P
  current := d
  uniform _ := RunsPreserve.refl _
  sameExports w := by
    obtain ⟨x, hx⟩ := exports
    exact ⟨x, x, hx w, hx w, List.Perm.refl x⟩

/-- A move's certificate: the same as today's `Transition`, quantified over presentations. -/
structure MoveCertificate (source : S.Program) where
  output : S.Program
  preserves : ∀ d, PreservesIn d source output
  sameExports : SameExportsIn source output

/-- Moves keep the presentation. -/
def ProvenPresented.applyMove (st : ProvenPresented S) (c : MoveCertificate st.program) : ProvenPresented S :=
  { st with
    program := c.output
    uniform := fun d => (st.uniform d).trans (c.preserves d)
    sameExports := st.sameExports.trans c.sameExports }

/-- Renames keep the program and change the presentation. Preconditions are
checked by the caller (`RenameAdmissible`) and by publication. -/
def ProvenPresented.applyRename (st : ProvenPresented S) (r : Rename) : ProvenPresented S :=
  { st with current := r.apply st.current }

/-- The graph route compares every step with the original, not with the
previous step. A uniform certificate against the original replaces the
program, whatever renames came before. -/
def ProvenPresented.applyGraphStep (st : ProvenPresented S) (next : S.Program)
    (preserves : ∀ d, PreservesIn d st.baseline next) (sameExports : SameExportsIn st.baseline next) :
    ProvenPresented S :=
  { st with program := next, uniform := preserves, sameExports }

/-- **Guarantee without premise.** The output, as published, agrees with the
baseline under the output's presentation. -/
theorem ProvenPresented.guarantee (st : ProvenPresented S) :
    RunsPreserve (fun w n => S.run st.current w n st.baseline) (fun w n => S.run st.current w n st.program) :=
  st.uniform st.current

/-- The minifier's premise: renaming does not change what the input does. -/
def DisplayIndependent (P : S.Program) (d d' : Presentation) : Prop :=
  RunsPreserve (fun w n => S.run d w n P) (fun w n => S.run d' w n P)

/-- **Plain equality** to the input as it was spelled, under the minifier's premise. -/
theorem ProvenPresented.plain (st : ProvenPresented S)
    (independent : DisplayIndependent st.baseline st.input st.current) :
    RunsPreserve (fun w n => S.run st.input w n st.baseline) (fun w n => S.run st.current w n st.program) :=
  independent.trans st.guarantee

/-- Without renames the presentation never changes, and the guarantee is
today's, under the input's spelling. -/
theorem ProvenPresented.plain_of_unrenamed (st : ProvenPresented S) (same : st.current = st.input) :
    RunsPreserve (fun w n => S.run st.input w n st.baseline) (fun w n => S.run st.current w n st.program) := by
  rw [same]
  exact st.uniform st.input

/-! ## Lifting today's move proofs (landing step 1)

While identities are spellings, today's evaluator is the identity evaluator at
one presentation. The obligation below is what step 1 must deliver; it is a
field because its proof depends on where the presentation lives. With the
presentation carried by the world and `DisplayName`s in the heap, every
existing `Preserves (fun _ => True)` already quantifies over it, and `lift` is
a restatement. With an explicit evaluator parameter, the move proofs are
re-elaborated with `d` as a variable. -/
structure LegacyBridge (S : PresentedSemantics) where
  ofLegacy : Program → S.Program
  /-- The presentation an input lowered by today's frontend spells. -/
  spelling : Program → Presentation
  run_spelling : ∀ P w n, S.run (spelling P) w n (ofLegacy P) = runProgram w n P
  exports_eq : ∀ P w, S.exports w (ofLegacy P) = exports w P
  lift : ∀ {a b : Program}, LinkedBehavior.Preserves (fun _ => True) a b → ∀ d, PreservesIn d (ofLegacy a) (ofLegacy b)

/-- An accepted move of today's checker, as a certificate. -/
def LegacyBridge.certificate (B : LegacyBridge S) {a b : Program}
    (preserves : LinkedBehavior.Preserves (fun _ => True) a b) (same : SameExports a b) : MoveCertificate (B.ofLegacy a) where
  output := B.ofLegacy b
  preserves := B.lift preserves
  sameExports := by
    intro w
    obtain ⟨x, y, hx, hy, xy⟩ := same w
    exact ⟨x, y, (B.exports_eq a w).trans hx, (B.exports_eq b w).trans hy, xy⟩

/-- Step 1 sanity check: under the input's spelling, the lifted certificate is today's guarantee. -/
theorem LegacyBridge.certificate_spelling (B : LegacyBridge S) {a b : Program}
    (preserves : LinkedBehavior.Preserves (fun _ => True) a b) :
    RunsPreserve (fun w n => runProgram w n a) (fun w n => S.run (B.spelling a) w n (B.ofLegacy b)) := by
  have lifted := B.lift preserves (B.spelling a)
  unfold PreservesIn at lifted
  simpa only [B.run_spelling] using lifted

end CoreJS.Presentation
