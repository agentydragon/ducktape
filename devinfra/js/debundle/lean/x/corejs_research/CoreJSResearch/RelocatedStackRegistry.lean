module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! A one-frame stack registry on an ordinary null-prototype object. The caller must
establish the rendered strings, the genuine property accesses, and that enumerable
keys are non-index strings (as V8's "Error\\n    at ..." strings are). The parser
extracts a filename from the registered stack and from the reported exception.
The latter need not have a registration of its own. -/

namespace CoreJS.RelocatedStackRegistry

/-- A presentation at the reached capture sites. Sites are logical identities. -/
structure Presentation (Site : Type) where
  stack : Site → String
  file : Site → String

/-- One own, enumerable, writable and configurable registry entry. -/
def data (id : String) : Property :=
  .data (.str id) true true true

/-- Execute a registration using the evaluator's own property update. -/
def register (p : Presentation Site) (props : List (PropertyKey × Property)) (row : Site × String) :=
  setOwn props (.str (p.stack row.1)) (data row.2)

/-- Insertion order of logical sites with the latest ID at each. -/
def put [DecidableEq Site] (rows : List (Site × String)) (row : Site × String) :=
  if rows.any (fun old => decide (old.1 = row.1)) then
    rows.map fun old => if old.1 = row.1 then (old.1, row.2) else old
  else rows ++ [row]

def render (p : Presentation Site) (row : Site × String) : PropertyKey × Property :=
  (.str (p.stack row.1), data row.2)

private theorem register_render [DecidableEq Site] (p : Presentation Site) (rows : List (Site × String))
    (row : Site × String) (distinct : ∀ a b, p.stack a = p.stack b → a = b) :
    register p (rows.map (render p)) row = (put rows row).map (render p) := by
  have same (x : Site × String) :
      ((render p x).1 == PropertyKey.str (p.stack row.1)) = decide (x.1 = row.1) := by
    by_cases h : x.1 = row.1
    · simp [render, h]
    · have hn : p.stack x.1 ≠ p.stack row.1 := fun he => h (distinct _ _ he)
      simp [render, h, hn]
  simp only [register, setOwn, List.any_map, put]
  simp only [Function.comp_def, same]
  split
  · simp only [List.map_map]
    apply List.map_congr_left
    intro x _
    simp only [Function.comp_apply, same]
    split <;> simp_all [render]
  · simp [render]

/-- A whole log, including repeated registrations, produces the same ordered
logical rows under either injective rendering. No collision can be hidden by
treating the two heaps as unordered bags of IDs. -/
theorem register_log [DecidableEq Site] (p : Presentation Site) (log rows : List (Site × String))
    (distinct : ∀ a b, p.stack a = p.stack b → a = b) :
    log.foldl (register p) (rows.map (render p)) =
      (log.foldl put rows).map (render p) := by
  induction log generalizing rows with
  | nil => rfl
  | cons row rest ih =>
    simp only [List.foldl_cons, register_render _ _ _ distinct, ih]

/-- Actual own-key enumeration (not just order in the backing property list).
Stack text cannot be an array index in the supported engine profile. -/
theorem registry_keys (p : Presentation Site) (rows : List (Site × String))
    (nonIndex : ∀ site, arrayIndex? (p.stack site) = none) :
    ownPropertyKeys (rows.map (render p)) = rows.map (fun row => PropertyKey.str (p.stack row.1)) := by
  have empty {α β : Type} (xs : List α) : xs.filterMap (fun _ => (none : Option β)) = [] := by
    induction xs <;> simp_all
  simp [ownPropertyKeys, List.filterMap_map, Function.comp_def, render, PropertyKey.string?, nonIndex, empty]

private theorem lookup_render [DecidableEq Site] (p : Presentation Site) (rows : List (Site × String))
    (site : Site) (distinct : ∀ a b, p.stack a = p.stack b → a = b) :
    (rows.map (render p)).lookup (.str (p.stack site)) = (rows.lookup site).map data := by
  induction rows with
  | nil => rfl
  | cons row rest ih =>
    rcases row with ⟨other, id⟩
    by_cases same : site = other
    · subst other; simp [render, List.lookup]
    · have ne := fun h => same (distinct _ _ h)
      simp [render, List.lookup, beq_eq_false_iff_ne.mpr same, beq_eq_false_iff_ne.mpr ne, ih]

/-- Enumerate actual own keys, parse the filename from each string, and read
back its descriptor by that key. All descriptors on the admitted registry
are enumerable own data properties. The last matching filename wins. -/
def readRegistry (parse : String → Option String) (sample : String) (props : List (PropertyKey × Property)) :=
  (ownPropertyKeys props).foldl (fun acc key =>
    if key.string?.bind parse = some sample then props.lookup key else acc) none

def attachment [DecidableEq Site] (p : Presentation Site) (sample : Site)
    (table rows : List (Site × String)) (previous : Option Property) :=
  rows.foldl (fun acc row =>
    if p.file row.1 = p.file sample then (table.lookup row.1).map data else acc) previous

private theorem read_render [DecidableEq Site] (p : Presentation Site) (parse : String → Option String)
    (rows : List (Site × String)) (sample : Site)
    (distinct : ∀ a b, p.stack a = p.stack b → a = b)
    (nonIndex : ∀ a, arrayIndex? (p.stack a) = none)
    (parses : ∀ a, parse (p.stack a) = some (p.file a)) :
    readRegistry parse (p.file sample) (rows.map (render p)) = attachment p sample rows rows none := by
  simp [readRegistry, registry_keys _ _ nonIndex, List.foldl_map, attachment,
    PropertyKey.string?, parses, lookup_render _ _ _ distinct]

/-- Compare the actual filename-indexed reader over the two rendered
registries, including overwrites and readbacks, for any common registration
log. Preserving filename comparisons suffices; filenames need not be equal. -/
theorem reader_preserved [DecidableEq Site] (src dst : Presentation Site) (parse : String → Option String)
    (log : List (Site × String)) (sample : Site)
    (srcDistinct : ∀ a b, src.stack a = src.stack b → a = b)
    (dstDistinct : ∀ a b, dst.stack a = dst.stack b → a = b)
    (srcKeys : ∀ a, arrayIndex? (src.stack a) = none) (dstKeys : ∀ a, arrayIndex? (dst.stack a) = none)
    (srcParse : ∀ a, parse (src.stack a) = some (src.file a))
    (dstParse : ∀ a, parse (dst.stack a) = some (dst.file a))
    (hits : ∀ a, src.file a = src.file sample ↔ dst.file a = dst.file sample) :
    readRegistry parse (src.file sample) (log.foldl (register src) []) =
      readRegistry parse (dst.file sample) (log.foldl (register dst) []) := by
  rw [show log.foldl (register src) [] = _ from register_log src log [] srcDistinct,
      show log.foldl (register dst) [] = _ from register_log dst log [] dstDistinct,
      read_render _ _ _ _ srcDistinct srcKeys srcParse, read_render _ _ _ _ dstDistinct dstKeys dstParse]
  simp only [attachment, hits]

/-- Two distinct stack keys with unchanged values do not suffice. A frame
moved away from both registrations no longer receives the second ID. -/
theorem split_file_counterexample :
    let src : Presentation Nat := ⟨fun i => "Error:entry:" ++ toString i, fun _ => "entry"⟩
    let dst : Presentation Nat := ⟨fun i => if i = 2 then "Error:worker:0" else "Error:entry:" ++ toString i,
      fun i => if i = 2 then "worker" else "entry"⟩
    let rows := [(0, "updated"), (1, "second")]
    rows.map (render src) = rows.map (render dst) ∧
      attachment src 2 rows rows none = some (data "second") ∧ attachment dst 2 rows rows none = none := by
  simp [render, attachment, data, List.lookup]

end CoreJS.RelocatedStackRegistry

end
