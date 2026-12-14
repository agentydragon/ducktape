module

public import Operations.CallableReceiver
public import Operations.CallableSource
public import Operations.GraphRealization
public import Operations.GraphTrace
public import EsmSplit.ModuleFiles

public section

namespace EsmSplit.Approaches.Operations.CallablePromotion

open ModuleFiles

abbrev Entry := (Nat × Nat) × String
abbrev Entries := List Entry

/-- Nested functions cost their full UTF-8 length again, even inside
another charged slice. Reject the whole submission on overflow. -/
def maxEntries := 128
def maxBytes := 1048576

def bytes (entries : Entries) : Nat := (entries.map fun e => e.2.utf8ByteSize).sum

structure Bounded (entries : Entries) : Prop where
  count : entries.length ≤ maxEntries
  total : bytes entries ≤ maxBytes
  distinct : (entries.map Prod.fst).Nodup

def bounds (entries : Entries) : Except String (PLift (Bounded entries)) := do
  if h : entries.length ≤ maxEntries then
    if b : bytes entries ≤ maxBytes then
      if d : (entries.map Prod.fst).Nodup then return ⟨h, b, d⟩
      else throw "duplicate callable source key"
    else throw "callable source byte limit exceeded"
  else throw "callable source count limit exceeded"

/-- The strings actually sent to the parser, including files with no
requested sites. Missing physical text cannot supply a location. -/
def parserInputs (plan : CallableReceiver.Plan) (tree : Readback) : List String :=
  plan.input.files.toList.map (·.1.source) ++ tree.files.toList.filterMap (·.2.sourceText)

def units (plan : CallableReceiver.Plan) : Nat :=
  plan.input.nextUnit.toNat + (plan.final.checked.program.modules.map (·.body.length)).sum

/-- Work after plan preparation and readback. Charge full file bytes per
row as well: raw UTF-16 slicing can traverse both entire sources. -/
abbrev Within (texts : List String) (unitCount rows : Nat) : Prop :=
  let total := (texts.map String.utf8ByteSize).sum
  texts.length ≤ 256 ∧ total ≤ 4194304 ∧ unitCount ≤ 16384 ∧ total * rows ≤ 536870912

def preflight (texts : List String) (unitCount rows : Nat) :
    Except String (PLift (Within texts unitCount rows)) :=
  if h : Within texts unitCount rows then .ok ⟨h⟩
  else .error "callable source replay work limit exceeded"

private structure Parsed where
  text : String
  nodes : Array ESTree.TopLevel
  parsed : CallableSource.parse? text = some nodes

def cache? (texts : List String) {unitCount rows : Nat} (_ : Within texts unitCount rows) :
    Option CallableSource.Lookup := do
  let files : List Parsed ← texts.mapM fun text =>
    match h : CallableSource.parse? text with
    | none => none
    | some nodes => some ⟨text, nodes, h⟩
  return fun text => files.findSome? fun file =>
    if eq : file.text = text then some ⟨file.nodes, by rw [← eq]; exact file.parsed⟩ else none

variable {plan : CallableReceiver.Plan} {tree : Readback} {entries : Entries}

/-- A supplied entry is discharged only by the exact result of physical
checking for its own lexical coordinate on this strict replay. -/
def Valid (plan : CallableReceiver.Plan) (tree : Readback)
    (physical : GraphRealization.Realized plan.input plan.initial plan.final plan.ops tree)
    (e : Entry) : Prop :=
  ∃ evidence, CallableSource.check? physical.toChecked e.1.1 e.1.2 = some evidence ∧
    evidence.text = e.2

/-- Only the supplied entries have been validated. Even an empty list
can satisfy this predicate; publication requires the independent ForView. -/
structure Checked (plan : CallableReceiver.Plan) (tree : Readback) (entries : Entries) : Prop where
  bounded : Bounded entries
  work : Within (parserInputs plan tree) (units plan) entries.length
  physical : GraphRealization.Realized plan.input plan.initial plan.final plan.ops tree
  supplied : ∀ e ∈ entries, Valid plan tree physical e

private def scan (lookup : CallableSource.Lookup) (plan : CallableReceiver.Plan) (tree : Readback)
    (physical : GraphRealization.Realized plan.input plan.initial plan.final plan.ops tree) :
    (xs : Entries) → Except String (PLift (∀ e ∈ xs, Valid plan tree physical e))
  | [] => pure ⟨by simp⟩
  | e :: rest => do
    let some ⟨(src, dst), located⟩ :=
      CallableSource.cachedLocations? lookup plan.input plan.initial plan.final tree e.1.1
      | throw "missing or changed physical callable source"
    match found : CallableSource.checkAt? physical.toChecked e.1.1 e.1.2 src dst located with
    | none => throw "missing or changed physical callable source"
    | some evidence =>
      if same : evidence.text = e.2 then
        let ⟨tail⟩ ← scan lookup plan tree physical rest
        return ⟨by
          intro item mem
          rcases List.mem_cons.mp mem with rfl | later
          · exact ⟨evidence, (CallableSource.check_of_locations _ located).trans found, same⟩
          · exact tail item later⟩
      else throw "callable source differs from the supplied text"

/-- This checks every supplied entry. It cannot establish which entries
belong to the startup view; that requires a separate derivation. -/
def check (plan : CallableReceiver.Plan) (tree : Readback) (entries : Entries) :
    Except String (PLift (Checked plan tree entries)) := do
  let ⟨bounded⟩ ← bounds entries
  let texts := parserInputs plan tree
  let ⟨work⟩ ← preflight texts (units plan) entries.length
  let ⟨physical⟩ ← GraphRealization.check plan.input plan.initial plan.final tree
  let realized := physical.strict plan.initialized plan.moved
  let some lookup := cache? texts work | throw "callable source reparse failed"
  let ⟨supplied⟩ ← scan lookup plan tree realized entries
  return ⟨bounded, work, realized, supplied⟩

theorem Checked.exact (h : Checked plan tree entries) {unit part : Nat} {text : String}
    (member : ((unit, part), text) ∈ entries) :
    ∃ src dst, CallableSource.locations? plan.input plan.initial plan.final tree unit = some (src, dst) ∧
      CallableSource.raw? src unit part = some text ∧ CallableSource.raw? dst unit part = some text := by
  obtain ⟨e, _, same⟩ := h.supplied _ member
  change e.text = text at same
  rw [← same]
  exact e.exact

theorem Checked.installed (h : Checked plan tree entries) :
    (GraphRealization.decode plan.input plan.final tree >>=
      (CoreJS.LinkedInput.installTemplates · plan.final.templates)) = .ok plan.final.layout.installed :=
  h.physical.installed

/-- The integration must fix the actual derivation. A successful check of a
subset, or a derivation for another display, does not discharge this obligation. -/
abbrev Derive := CallableReceiver.Plan → CoreJS.Display → Option Entries

structure ForView (derive : Derive) (plan : CallableReceiver.Plan) (tree : Readback) (entries : Entries) : Prop
    extends Checked plan tree entries where
  whole : derive plan plan.final.startupDisplay = some entries

def checkView (derive : Derive) (plan : CallableReceiver.Plan) (tree : Readback) (entries : Entries) :
    Except String (PLift (ForView derive plan tree entries)) := do
  let ⟨checked⟩ ← check plan tree entries
  if whole : derive plan plan.final.startupDisplay = some entries then
    return ⟨checked, whole⟩
  else throw "callable source view is missing or different"

/-- Coverage is relative to a fixed projection of the original plan and
its accepted display. Membership is in that projection, not a claim
from the supplier of the staged text. -/
theorem ForView.required_exact {derive : Derive} {required : Entries}
    (h : ForView derive plan tree entries)
    (view : derive plan plan.final.startupDisplay = some required)
    {unit part : Nat} {text : String} (member : ((unit, part), text) ∈ required) :
    ∃ src dst, CallableSource.locations? plan.input plan.initial plan.final tree unit = some (src, dst) ∧
      CallableSource.raw? src unit part = some text ∧ CallableSource.raw? dst unit part = some text := by
  have same := Option.some.inj (view.symm.trans h.whole)
  rw [same] at member
  exact h.toChecked.exact member

theorem ForView.unique {derive : Derive} {other : Entries}
    (a : ForView derive plan tree entries) (b : ForView derive plan tree other) : entries = other :=
  Option.some.inj (a.whole.symm.trans b.whole)

end EsmSplit.Approaches.Operations.CallablePromotion

end
