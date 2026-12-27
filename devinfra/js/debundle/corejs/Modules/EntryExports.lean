module

public import CoreJS.Runtime.Dispatch
public import Std.Data.HashMap
import CoreJS.State.KeyLookup

@[expose] public section

/-! Entry namespace diagnostics use the public name and the resolved live cell.
Only a failed permutation check builds the comparison indexes and examples. -/

namespace CoreJS.EntryExports

abbrev Bindings :=
  List (Name × Addr)

/-- Reordering a namespace with unique public names preserves the live
cell returned by every lookup, including a miss. -/
theorem lookup_eq_of_perm {names exported : Bindings} (perm : names.Perm exported)
    (unique : (names.map Prod.fst).Nodup) (name : Name) :
    names.lookup name = exported.lookup name := by
  cases found : names.lookup name with
  | none =>
    symm
    exact lookup_none_iff_not_mem_keys.mpr (fun h =>
      lookup_none_iff_not_mem_keys.mp found ((perm.map Prod.fst).mem_iff.mpr h))
  | some addr =>
    symm
    exact lookup_of_mem (perm.mem_iff.mp (lookup_mem found)) fun _ h =>
      nodup_keys unique (perm.mem_iff.mpr h) (lookup_mem found)

def resolveCells (entry : String) (linked : List (Module × Env)) : Except String Bindings := do
  let some (m, env) := linked.find? (fun (m, _) => m.name == entry) | throw "missing linked entry"
  m.exports.mapM fun binding => do
    let publicName := binding.publicName
    let localName := binding.localName
      let some cell := env.vars.lookup localName | throw s!"unbound entry export {publicName}"
      return (publicName, cell)

/-- Standalone programs can reach the checker without the input scope check.
A permutation of repeated names need not preserve lookup. -/
def resolve (entry : String) (linked : List (Module × Env)) : Except String Bindings := do
  let cells ← resolveCells entry linked
  if (cells.map Prod.fst).Nodup then return cells
  else Except.error s!"{entry}: repeated public export name"

theorem resolve_unique {entry linked cells} (ok : resolve entry linked = .ok cells) :
    (cells.map Prod.fst).Nodup := by
  cases h : resolveCells entry linked with
  | error e => simp [resolve, h, bind, Except.bind] at ok
  | ok xs =>
    by_cases unique : (xs.map Prod.fst).Nodup
    · simp [resolve, h, bind, Except.bind, unique, pure, Except.pure] at ok
      exact ok ▸ unique
    · simp [resolve, h, bind, Except.bind, unique] at ok

def label (name : Name) : String :=
  if name.length ≤ 80 then name.quote else (name.take 80).toString.quote ++ "…"

def cell (a : Addr) : String :=
  s!"@{a.region}.{a.index}"

structure Examples where
  count : Nat := 0
  shown : Array String := #[]

def Examples.add (xs : Examples) (describe : Unit → String) : Examples :=
  ⟨xs.count + 1, if xs.shown.size < 3 then xs.shown.push (describe ()) else xs.shown⟩

def Examples.render (xs : Examples) (kind : String) : String :=
  let suffix := if xs.count > xs.shown.size then ", …" else ""
  if xs.count == 0 then s!"{kind} 0"
  else s!"{kind} {xs.count}: {String.intercalate ", " xs.shown.toList}{suffix}"

/-- Explain a rejection in declaration order. Whichever cells currently hold
the same value still differ when their addresses differ. -/
def mismatch (original candidate : Bindings) : String :=
  Id.run do
    let before := Std.HashMap.ofList original
    let after := Std.HashMap.ofList candidate
    let header := "entry exports resolve to different linked cells"
    -- The input linker checks uniqueness. Do not collapse duplicate keys into
    -- spurious name-level evidence for a malformed standalone program.
    if before.size != original.length || after.size != candidate.length then
      return header ++ ": repeated public export name"
    let mut extra : Examples := {}
    let mut missing : Examples := {}
    let mut changed : Examples := {}
    for (name, a) in original do
      match after[name]? with
      | none =>
        missing := missing.add fun _ => s!"{label name} (original cell {cell a})"
      | some b =>
        if a != b then
          changed :=
            changed.add fun _ =>
              s!"{label name} (original cell {cell a} -> candidate cell {cell b})"
    for (name, b) in candidate do
      unless before.contains name do
        extra := extra.add fun _ => s!"{label name} (candidate cell {cell b})"
    return String.intercalate "; "
        [header, extra.render "extra", missing.render "missing", changed.render "retargeted"]

end CoreJS.EntryExports

end
