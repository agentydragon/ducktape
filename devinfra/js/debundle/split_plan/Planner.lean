module

public import SplitPlan.Plan

@[expose] public section

/-!
# Deciding the checks fast

`Plan.lean` states each check as a plain `∀ … ∈ …`. Evaluating those literally scans lists inside
loops. Here each check gets an algorithm that looks things up in `TreeSet`/`TreeMap` tables built
once, and a theorem that it computes the same thing as the statement. `decide` (compiled) and
`decide +kernel` both run these algorithms through the `Decidable` instances at the bottom.
-/

namespace SplitPlan

open Std (compare_eq_iff_eq compare_self)

/-! ## Duplicates, found with a set -/

section generic

variable {α : Type} [Ord α]

def nodupFrom (seen : Std.TreeSet α) : List α → Bool
  | [] => true
  | x :: l => !seen.contains x && nodupFrom (seen.insert x) l

theorem contains_false_iff {s : Std.TreeSet α} {x : α} : s.contains x = false ↔ x ∉ s := by
  constructor
  · intro h hm
    have := Std.TreeSet.mem_iff_contains.1 hm
    rw [h] at this; exact Bool.noConfusion this
  · intro h
    cases hc : s.contains x
    · rfl
    · exact absurd (Std.TreeSet.mem_iff_contains.2 hc) h

variable [Std.TransOrd α] [Std.LawfulEqOrd α]

theorem nodupFrom_iff :
    ∀ (l : List α) (seen : Std.TreeSet α), nodupFrom seen l = true ↔ l.Nodup ∧ ∀ x ∈ l, x ∉ seen
  | [], seen => by simp [nodupFrom]
  | x :: l, seen => by
    rw [nodupFrom, Bool.and_eq_true, nodupFrom_iff l (seen.insert x), List.nodup_cons]
    simp only [Bool.not_eq_true', contains_false_iff, mem_insert_iff, List.mem_cons]
    constructor
    · rintro ⟨hx, ⟨hnd, h2⟩⟩
      exact
        ⟨⟨fun hm => (h2 x hm (Or.inl rfl)), hnd⟩, fun y hy => by
          rcases hy with rfl | hy
          · exact hx
          · exact fun hs => h2 y hy (Or.inr hs)⟩
    · rintro ⟨⟨hxl, hnd⟩, h2⟩
      refine ⟨h2 x (Or.inl rfl), hnd, fun y hy hs => ?_⟩
      rcases hs with rfl | hs
      · exact hxl hy
      · exact h2 y (Or.inr hy) hs

end generic

def nodupB (l : List Name) : Bool :=
  nodupFrom ∅ l

theorem nodupB_iff (l : List Name) : nodupB l = true ↔ l.Nodup := by
  rw [nodupB, nodupFrom_iff]; simp

/-! ## Permutes, with a set -/

def permutesB (n : Nat) (ord : List Nat) : Bool :=
  nodupFrom (∅ : Std.TreeSet Nat) ord && ord.all (· < n) &&
    (List.range n).all (ord.foldl (·.insert ·) (∅ : Std.TreeSet Nat)).contains

theorem permutesB_iff (n : Nat) (ord : List Nat) :
    permutesB n ord = true ↔ ord.Nodup ∧ (∀ x ∈ ord, x < n) ∧ ∀ x ∈ List.range n, x ∈ ord := by
  rw [permutesB, Bool.and_eq_true, Bool.and_eq_true, nodupFrom_iff]
  simp only [List.all_eq_true, decide_eq_true_eq, ← Std.TreeSet.mem_iff_contains, mem_foldl_insert,
    Std.TreeSet.not_mem_emptyc, false_or, not_false_eq_true, implies_true, and_true, and_assoc]

/-! ## PlannedModule tables

`Hygienic` and `Linkable` ask, for each name a statement mentions or a module imports, what the
module declares, exports (`PlannedModule.exportsLocal`) and imports. Scanning the module for each answer is quadratic
in its size. `PlannedModule.tab` answers all three with lookups. -/

structure ModTab where
  declared : NameSet
  exported : NameSet
  /-- the module that the first `import` listing the name comes from -/
  importedFrom : Std.TreeMap Name ModName

def PlannedModule.tab (arr : Array UnitSummary) (m : PlannedModule) : ModTab where
  declared := m.stmts.foldl (fun acc i => (arr.getD i default).defs.foldl (·.insert ·) acc) ∅
  exported := ((m.namedExportsFrom arr).map (·.localName)).foldl (·.insert ·) ∅
  importedFrom := m.imports.foldr (fun e acc => e.2.foldr (fun u acc => acc.insert u e.1) acc) ∅

theorem mem_foldl_decl (arr : Array UnitSummary) :
    ∀ (l : List Nat) (acc : NameSet) (u : Name),
      u ∈ l.foldl (fun acc i => (arr.getD i default).defs.foldl (·.insert ·) acc) acc ↔
        u ∈ acc ∨ ∃ i ∈ l, u ∈ (arr.getD i default).defs
  | [], acc, u => by simp
  | i :: l, acc, u => by
    rw [List.foldl_cons, mem_foldl_decl arr l, mem_foldl_insert]
    simp only [List.mem_cons]
    constructor
    · rintro ((h | h) | ⟨j, hj, h⟩)
      · exact Or.inl h
      · exact Or.inr ⟨i, Or.inl rfl, h⟩
      · exact Or.inr ⟨j, Or.inr hj, h⟩
    · rintro (h | ⟨j, rfl | hj, h⟩)
      · exact Or.inl (Or.inl h)
      · exact Or.inl (Or.inr h)
      · exact Or.inr ⟨j, hj, h⟩

theorem PlannedModule.tab_declared (B : UnitSummaries) (m : PlannedModule) (u : Name) :
    (m.tab B.toArray).declared.contains u = m.declares B u := by
  rw [Bool.eq_iff_iff, ← Std.TreeSet.mem_iff_contains]
  simp only [PlannedModule.tab]
  rw [mem_foldl_decl]
  simp only [Std.TreeSet.not_mem_emptyc, false_or, PlannedModule.declares, List.any_eq_true,
    List.contains_iff_mem, UnitSummaries.toArray_getD]

theorem PlannedModule.tab_exported (B : UnitSummaries) (m : PlannedModule) (u : Name) :
    (m.tab B.toArray).exported.contains u = m.exportsLocal B u := by
  rw [Bool.eq_iff_iff, ← Std.TreeSet.mem_iff_contains]
  simp only [PlannedModule.tab, mem_foldl_insert, Std.TreeSet.not_mem_emptyc, false_or,
    PlannedModule.exportsLocal, PlannedModule.namedExports, List.any_eq_true, List.mem_map, beq_iff_eq]

theorem foldr_insert_get (src : ModName) :
    ∀ (names : List Name) (acc : Std.TreeMap Name ModName) (u : Name),
      (names.foldr (fun u acc => acc.insert u src) acc)[u]? =
        if u ∈ names then some src else acc[u]?
  | [], acc, u => by simp
  | d :: ds, acc, u => by
    rw [List.foldr_cons, Std.TreeMap.getElem?_insert, foldr_insert_get src ds]
    by_cases h : d = u
    · subst h; simp [compare_self]
    · have hc : compare d u ≠ .eq := fun e => h (compare_eq_iff_eq.1 e)
      simp [hc, Ne.symm h]

theorem PlannedModule.tab_importedFrom (arr : Array UnitSummary) (m : PlannedModule) (u : Name) :
    (m.tab arr).importedFrom[u]? = (m.imports.find? (·.2.contains u)).map (·.1) := by
  simp only [PlannedModule.tab]
  induction m.imports with
  | nil => simp
  | cons e rest ih =>
    rw [List.foldr_cons, foldr_insert_get e.1 e.2, ih, List.find?_cons]
    by_cases h : e.2.contains u = true
    · simp [List.contains_iff_mem.1 h]
    · have h' : u ∉ e.2 := fun hm => h (List.contains_iff_mem.2 hm)
      simp [h']

/-! ## Hygienic and Linkable, with tables -/

def ModulePlan.tabs (arr : Array UnitSummary) (P : ModulePlan) : List (PlannedModule × ModTab) :=
  P.mods.map fun m => (m, m.tab arr)

/-- The table of the first module with each name (`ModulePlan.find`). -/
def tabsByName (ts : List (PlannedModule × ModTab)) : Std.TreeMap ModName ModTab :=
  ts.foldr (fun e acc => acc.insert e.1.name e.2) ∅

theorem tabsByName_get :
    ∀ (ts : List (PlannedModule × ModTab)) (src : ModName),
      (tabsByName ts)[src]? = (ts.find? (·.1.name == src)).map (·.2)
  | [], src => by simp [tabsByName]
  | e :: rest, src => by
    rw [tabsByName, List.foldr_cons, Std.TreeMap.getElem?_insert]
    rw [← tabsByName, tabsByName_get rest src, List.find?_cons]
    by_cases h : e.1.name = src
    · simp [h, compare_self]
    · have hc : compare e.1.name src ≠ .eq := fun c => h (compare_eq_iff_eq.1 c)
      have hb : (e.1.name == src) = false := by simpa using h
      simp [hc, hb]

theorem ModulePlan.tabsByName_get (B : UnitSummaries) (P : ModulePlan) (src : ModName) :
    (tabsByName (P.tabs B.toArray))[src]? = (P.find src).map (·.tab B.toArray) := by
  rw [_root_.SplitPlan.tabsByName_get, ModulePlan.tabs, List.find?_map, ModulePlan.find]
  simp [Function.comp_def, Option.map_map]

/-- `ModulePlan.resolve`, with the tables. -/
def resolveT (byName : Std.TreeMap ModName ModTab) (m : PlannedModule) (t : ModTab) (u : Name) : Binding :=
  if t.declared.contains u then .declared m.name
  else
    match t.importedFrom[u]? with
    | none => .global
    | some src =>
      if (byName[src]?).any (fun s => s.declared.contains u && s.exported.contains u) then
        .declared src
      else .unbound

/-- `ModulePlan.declaredIn`, with the tables. -/
def declaredInT (ts : List (PlannedModule × ModTab)) (u : Name) : Binding :=
  match ts.find? (·.2.declared.contains u) with
  | some e => .declared e.1.name
  | none => .global

theorem declaredInT_eq (B : UnitSummaries) (P : ModulePlan) (u : Name) :
    declaredInT (P.tabs B.toArray) u = P.declaredIn B u := by
  simp only [declaredInT, ModulePlan.tabs, ModulePlan.declaredIn, List.find?_map, Function.comp_def,
    PlannedModule.tab_declared]
  cases P.mods.find? (·.declares B u) <;> simp

theorem any_tab (B : UnitSummaries) (u : Name) (o : Option PlannedModule) :
    (o.map (·.tab B.toArray)).any (fun s => s.declared.contains u && s.exported.contains u) =
      (o.any (·.declares B u) && o.any (·.exportsLocal B u)) := by
  cases o <;> simp [PlannedModule.tab_declared, PlannedModule.tab_exported]

theorem resolveT_eq (B : UnitSummaries) (P : ModulePlan) (m : PlannedModule) (u : Name) :
    resolveT (tabsByName (P.tabs B.toArray)) m (m.tab B.toArray) u = P.resolve B m u := by
  simp only [resolveT, ModulePlan.resolve, PlannedModule.tab_declared, PlannedModule.tab_importedFrom]
  by_cases hd : m.declares B u = true
  · simp [hd]
  · simp only [hd, Bool.false_eq_true, ↓reduceIte]
    cases hf : m.imports.find? (·.2.contains u) with
    | none => simp
    | some
      e =>
      simp only [Option.map_some, ModulePlan.tabsByName_get, ModulePlan.declaresIn, ModulePlan.exportsName, any_tab]
      rfl

/-- `Hygienic`, with the tables. -/
def ModulePlan.hygienicB (arr : Array UnitSummary) (P : ModulePlan) : Bool :=
  let ts := P.tabs arr
  let byName := tabsByName ts
  ts.all fun e =>
    let same := fun u => resolveT byName e.1 e.2 u == declaredInT ts u
    (e.1.stmts.all fun i =>
      let s := arr.getD i default
      (s.eager ++ s.lazy).all same) &&
      e.1.entryExports.all fun exportBinding => same exportBinding.localName

theorem ModulePlan.hygienicB_iff (B : UnitSummaries) (P : ModulePlan) :
    P.hygienicB B.toArray = true ↔ Hygienic B P := by
  simp only [ModulePlan.hygienicB, Hygienic, List.all_eq_true, beq_iff_eq, UnitSummaries.toArray_getD,
    declaredInT_eq, Bool.and_eq_true]
  constructor
  · intro h m hm
    have := h (m, m.tab B.toArray) (List.mem_map.2 ⟨m, hm, rfl⟩)
    simpa only [resolveT_eq] using this
  · rintro h ⟨m, t⟩ he
    obtain ⟨m', hm', hmm⟩ := List.mem_map.1 he
    obtain ⟨rfl, rfl⟩ := Prod.mk.inj hmm
    simpa only [resolveT_eq] using h m' hm'

/-- `Linkable` for one module, with the tables. -/
def linkModB (byName : Std.TreeMap ModName ModTab) (m : PlannedModule) (t : ModTab) : Bool :=
  m.imports.all
      (fun i =>
        i.1 != m.name && (byName[i.1]?).isSome &&
          i.2.all fun u =>
            (byName[i.1]?).any fun s => s.declared.contains u && s.exported.contains u) &&
    nodupB (m.imports.map (·.1)) &&
    nodupB (m.imports.flatMap (·.2)) &&
    m.imports.all (fun i => i.2.all fun u => !t.declared.contains u) &&
    m.exports.all fun e => t.declared.contains e.localName

theorem linkModB_iff (B : UnitSummaries) (P : ModulePlan) (m : PlannedModule) :
    linkModB (tabsByName (P.tabs B.toArray)) m (m.tab B.toArray) = true ↔
      ((∀ e ∈ m.imports,
          e.1 ≠ m.name ∧
            (P.find e.1).isSome = true ∧
            ∀ u ∈ e.2, P.declaresIn B e.1 u = true ∧ P.exportsName B e.1 u = true) ∧
        (m.imports.map (·.1)).Nodup ∧
        (m.imports.flatMap (·.2)).Nodup ∧
        (∀ e ∈ m.imports, ∀ u ∈ e.2, m.declares B u = false) ∧
        (∀ e ∈ m.exports, m.declares B e.localName = true)) := by
  simp only [linkModB, Bool.and_eq_true, List.all_eq_true, bne_iff_ne, ne_eq, nodupB_iff,
    ModulePlan.tabsByName_get, Option.isSome_map, PlannedModule.tab_declared, ModulePlan.declaresIn,
    ModulePlan.exportsName, Bool.not_eq_true', any_tab, and_assoc]

def ModulePlan.linkableB (arr : Array UnitSummary) (P : ModulePlan) : Bool :=
  let ts := P.tabs arr
  let byName := tabsByName ts
  ts.all fun e => linkModB byName e.1 e.2

theorem ModulePlan.linkableB_iff (B : UnitSummaries) (P : ModulePlan) :
    P.linkableB B.toArray = true ↔ Linkable B P := by
  simp only [ModulePlan.linkableB, Linkable, List.all_eq_true]
  constructor
  · intro h m hm
    have := h (m, m.tab B.toArray) (List.mem_map.2 ⟨m, hm, rfl⟩)
    exact (linkModB_iff B P m).1 this
  · rintro h ⟨m, t⟩ he
    obtain ⟨m', hm', hmm⟩ := List.mem_map.1 he
    obtain ⟨rfl, rfl⟩ := Prod.mk.inj hmm
    exact (linkModB_iff B P m').2 (h m' hm')

/-! ## Faithful, with tables -/

theorem contains_foldl_insert (l : List Nat) (a : Nat) :
    (l.foldl (·.insert ·) (∅ : Std.TreeSet Nat)).contains a = decide (a ∈ l) := by
  rw [Bool.eq_iff_iff, ← Std.TreeSet.mem_iff_contains, mem_foldl_insert]
  simp

def indexedClaimants (mods : List (ModName × Std.TreeSet Nat)) (i : Nat) : List ModName :=
  (mods.filter fun (_, ids) => ids.contains i).map (·.1)

theorem indexedClaimants_eq (S : ModuleAssignment) (i : Nat) :
    indexedClaimants (S.modules.map fun (m, ids) => (m, ids.foldl (·.insert ·) ∅)) i = S.claimants i := by
  unfold indexedClaimants ModuleAssignment.claimants
  generalize S.modules = mods
  induction mods with
  | nil => rfl
  | cons x xs ih =>
    rcases x with ⟨m, ids⟩
    simp only [List.map_cons, List.filter_cons, contains_foldl_insert, List.contains_iff_mem]
    split <;> simp_all

/-- `Faithful`, with the claimants of each statement computed once and statement sets for the modules. -/
def faithfulB (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) : Bool :=
  let n := B.length
  let indexed := S.modules.map fun (m, ids) => (m, ids.foldl (·.insert ·) (∅ : Std.TreeSet Nat))
  let cl : List (Nat × List ModName) :=
    (List.range n).map fun i => (i, indexedClaimants indexed i)
  decide (P.entry = S.entry) && decide (P.mods.map (·.name) = S.modules.map (·.1)) &&
        nodupB (P.mods.map (·.name)) &&
        cl.all (fun e => e.2.length == 1) &&
        P.mods.all
          (fun m =>
            let ms := m.stmts.foldl (·.insert ·) (∅ : Std.TreeSet Nat)
            cl.all fun e => ms.contains e.1 == decide (e.2 = [m.name])) &&
      P.mods.all (fun m => m.stmts.all (· < n)) &&
    S.modules.all (fun e => e.2.all (· < n))

theorem faithfulB_iff (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) :
    faithfulB B S P = true ↔ Faithful B S P := by
  simp only [faithfulB, Faithful, Bool.and_eq_true, decide_eq_true_eq, nodupB_iff, List.all_eq_true,
    List.mem_map, beq_iff_eq, forall_exists_index, and_imp, forall_apply_eq_imp_iff₂,
    indexedClaimants_eq, and_assoc, contains_foldl_insert, decide_eq_decide]

/-! ## ExportsUnique, with a set -/

def ModulePlan.exportsUniqueB (arr : Array UnitSummary) (P : ModulePlan) : Bool :=
  P.mods.all fun m => nodupB ((m.publishedFrom arr).map (·.1) ++ m.exports.map (·.1))

theorem ModulePlan.exportsUniqueB_iff (B : UnitSummaries) (P : ModulePlan) :
    P.exportsUniqueB B.toArray = true ↔ ExportsUnique B P := by
  simp only [ModulePlan.exportsUniqueB, ExportsUnique, List.all_eq_true, nodupB_iff, PlannedModule.publicNames,
    PlannedModule.published]

/-! ## OrderOk, with tables built once -/

def orderOkB (arr : Array UnitSummary) (tab : Array NameSet) (ord : List Nat) : Bool :=
  decide (ord.Pairwise fun a b => a < b ∨ UnitSummaries.conflictT arr tab a b = false)

/-! ## The instances -/

instance (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) : Decidable (Faithful B S P) :=
  decidable_of_iff (faithfulB B S P = true) (faithfulB_iff B S P)

instance (B : UnitSummaries) (P : ModulePlan) : Decidable (Linkable B P) :=
  decidable_of_iff _ (ModulePlan.linkableB_iff B P)

instance (B : UnitSummaries) (P : ModulePlan) : Decidable (ExportsUnique B P) :=
  decidable_of_iff _ (ModulePlan.exportsUniqueB_iff B P)

instance (B : UnitSummaries) (P : ModulePlan) : Decidable (Hygienic B P) :=
  decidable_of_iff _ (ModulePlan.hygienicB_iff B P)

instance (B : UnitSummaries) (P : ModulePlan) : Decidable (Permutes B P) :=
  decidable_of_iff (permutesB B.length P.execOrder = true) (permutesB_iff B.length P.execOrder)

instance (B : UnitSummaries) (P : ModulePlan) : Decidable (OrderOk B P) :=
  decidable_of_iff (orderOkB B.toArray B.readsTab P.execOrder = true)
    (by simp only [orderOkB, decide_eq_true_eq, OrderOk, UnitSummaries.conflictT_eq])

instance (B : UnitSummaries) (S : ModuleAssignment) (P : ModulePlan) (order : Prop) [Decidable order] :
    Decidable (ValidWithOrder B S P order) := by
  unfold ValidWithOrder; infer_instance

end SplitPlan

end
