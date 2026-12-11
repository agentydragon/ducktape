module

public import EsmSplit.ESTree.OutputCheck
public import EsmSplit.ESTreeUnits

public section

namespace EsmSplit.Approaches.Operations.CallableReadback

open ESTree OutputCheck

/-- The parser's input bytes and original, graph-wide executable identities. -/
structure Input where
  sources : Std.TreeMap String String
  paths : Array String
  nodes : Array TopLevel

/-- Every emitted module and the original IDs the placement assigns its slots. -/
abbrev Placement := List (String × List Nat)

structure Site where
  id : Nat
  path : String
  unit : CallableUnit

private def atUnit (path : String) (id : Nat) (original : Original) (item : ModuleItem) :
    Except String (Option Site) := do
  let value ← (original.callableUnit item).mapError fun why => s!"{path} (unit {id}): {why}"
  return value.map (⟨id, path, ·⟩)

def originalSites (input : Input) (verbatim : List String) : Except String (List Site) := do
  unless input.nodes.size == input.paths.size do throw "original unit paths are incomplete"
  let sources := input.sources.map fun _ text => unedited text
  let mut sites := #[]
  for (item, id) in input.nodes.zipIdx do
    let name := input.paths[id]!
    unless verbatim.contains name do
      let some source := sources.get? name | throw s!"{name}: missing original source text"
      if let some site ← atUnit name id source item.item then sites := sites.push site
  return sites.toList

def rereadSites (files : Files) (placement : Placement) (verbatim : List String) : Except String (List Site) := do
  unless files.keys == (placement.map Prod.fst).mergeSort (· ≤ ·) do
    throw "reread modules differ from the placement"
  let mut sites := #[]
  for (name, ids) in placement do
    unless verbatim.contains name do
      let some file := files.get? name | throw s!"{name}: missing reread module"
      let some text := file.sourceText | throw s!"{name}: missing reread source text"
      let source := unedited text
      let units ← ESTreeUnits.nodes file
      let slots := ESTreeUnits.executableSlots units
      unless slots.size == ids.length do throw s!"{name}: incomplete executable ordinals"
      for (slot, id) in slots.toList.zip ids do
        if let some site ← atUnit name id source units[slot]!.item then sites := sites.push site
  return sites.toList.mergeSort (fun a b => decide (a.id ≤ b.id))

/-- The two inventories have exactly the same units, original unedited
callable source strings, and structural naming context in each unit. -/
def Same : List Site → List Site → Prop
  | [], [] => True
  | a :: as, b :: bs => a.id = b.id ∧ a.unit.texts = b.unit.texts ∧
      (a.unit.context == b.unit.context) = true ∧ Same as bs
  | _, _ => False

/-- A consumer can select any original callable unit and recover its emitted
location, unchanged source strings, and unchanged structural naming context. -/
theorem Same.retained {before after : List Site} (paired : Same before after)
    {source : Site} (mem : source ∈ before) :
    ∃ output ∈ after, source.id = output.id ∧ source.unit.texts = output.unit.texts ∧
      (source.unit.context == output.unit.context) = true := by
  induction before generalizing after with
  | nil => cases mem
  | cons head tail ih =>
    cases after with
    | nil => exact False.elim paired
    | cons target more =>
      obtain ⟨id, texts, context, rest⟩ := paired
      rcases List.mem_cons.mp mem with rfl | later
      · exact ⟨target, List.mem_cons_self, id, texts, context⟩
      · obtain ⟨target', found, facts⟩ := ih rest later
        exact ⟨target', List.mem_cons_of_mem _ found, facts⟩

private def refuse {α β : Type} (reasons : List String) (rest : Except (List String) α) :
    Except (List String) β :=
  .error (reasons ++ match rest with | .ok _ => [] | .error later => later)

/-- Both inventories are ordered by original unit ID. A gap on one side does
not prevent checking the next pair with a common ID. -/
private def compareSites : (left right : List Site) → Except (List String) (PLift (Same left right))
  | [], [] => .ok ⟨trivial⟩
  | [], bs => .error (bs.map fun b => s!"{b.path}: unexpected callable in unit {b.id}")
  | as, [] => .error (as.map fun a => s!"{a.path}: missing callable in unit {a.id}")
  | a :: as, b :: bs => do
    if id : a.id = b.id then
      let rest := compareSites as bs
      let loc := s!"{a.path} (unit {a.id} in {b.path})"
      let naming := s!"{loc}: callable naming context changed"
      let source := s!"{loc}: callable source text changed"
      if bytes : a.unit.texts = b.unit.texts then
        if context : (a.unit.context == b.unit.context) = true then
          let ⟨paired⟩ ← rest
          return ⟨id, bytes, context, paired⟩
        else
          refuse [naming] rest
      else
        refuse (if a.unit.context == b.unit.context then [source] else [source, naming]) rest
    else if a.id < b.id then
      refuse [s!"{a.path}: missing callable in unit {a.id}"] (compareSites as (b :: bs))
    else
      refuse [s!"{b.path}: unexpected callable in unit {b.id}"] (compareSites (a :: as) bs)
termination_by left right => left.length + right.length

def Verbatim (input : Input) (files : Files) (names : List String) : Prop :=
  ∀ name ∈ names, ∃ text, input.sources.get? name = some text ∧
    ((files.get? name).bind (·.sourceText)) = some text

private def checkVerbatim (input : Input) (files : Files) :
    (names : List String) → Except String (PLift (Verbatim input files names))
  | [] => .ok ⟨by simp [Verbatim]⟩
  | name :: rest => do
    match found : input.sources.get? name with
    | none => throw s!"{name}: missing original source"
    | some text =>
      if same : ((files.get? name).bind (·.sourceText)) = some text then
        let ⟨tail⟩ ← checkVerbatim input files rest
        return ⟨by
          intro n member
          rcases List.mem_cons.mp member with rfl | later
          · exact ⟨text, found, same⟩
          · exact tail n later⟩
      throw s!"{name}: verbatim output differs from original bytes"

/-- The physical, unrestored reread has each original source-text observation
under its actual checked unit identity. Verbatim modules keep their entire text,
including syntax represented by a stand-in. -/
def Corresponds (input : Input) (files : Files) (placement : Placement) (verbatim : List String) : Prop :=
  Verbatim input files verbatim ∧ ∃ before after,
    originalSites input verbatim = .ok before ∧ rereadSites files placement verbatim = .ok after ∧ Same before after

/-- Use a published certificate at a particular original callable unit. -/
theorem Corresponds.retained {input files placement verbatim before}
    (checked : Corresponds input files placement verbatim)
    (origin : originalSites input verbatim = .ok before) {source : Site} (member : source ∈ before) :
    ∃ after, rereadSites files placement verbatim = .ok after ∧
      ∃ output ∈ after, source.id = output.id ∧ source.unit.texts = output.unit.texts ∧
        (source.unit.context == output.unit.context) = true := by
  obtain ⟨_, original, emitted, originalRead, emittedRead, paired⟩ := checked
  have eq : before = original := Except.ok.inj (origin.symm.trans originalRead)
  exact ⟨emitted, emittedRead, paired.retained (eq ▸ member)⟩

def check (input : Input) (files : Files) (placement : Placement) (verbatim : List String) :
    Except String (PLift (Corresponds input files placement verbatim)) := do
  let ⟨unchanged⟩ ← checkVerbatim input files verbatim
  match hs : originalSites input verbatim, ht : rereadSites files placement verbatim with
  | .ok before, .ok after =>
    let ⟨compared⟩ ← (compareSites before after).mapError (String.intercalate "\n")
    return ⟨unchanged, before, after, hs, ht, compared⟩
  | .error why, _ | _, .error why => throw why

end EsmSplit.Approaches.Operations.CallableReadback

end
