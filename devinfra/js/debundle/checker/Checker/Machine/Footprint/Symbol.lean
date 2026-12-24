module

public import EsmSplit.CoreJS.State
public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

/-! Values that a prefix does not establish.

The probe state holds a symbol where a binding is initialized but its value
is unknown. A symbol is a host identity with a reserved name, so the checks
that refuse to inspect a host value refuse a symbol as well. The laws hold
for every `Valuation`, which gives each symbol the value it has in one run. -/

namespace Debundle.Checker.Footprint

open CoreJS

/-- The binding a symbol stands for, and how many statements ran before it
held the value. -/
def symbolOf? (name : String) : Option (Nat × Addr) :=
  match name.splitOn "." with
  | ["\x00", step, region, index] => do return (← step.toNat?, ⟨← region.toNat?, ← index.toNat?⟩)
  | _ => none

def symbolName (step : Nat) (a : Addr) : String := s!"\x00.{step}.{a.region}.{a.index}"

abbrev Valuation := String → Val

/-- Replace symbols by their values. Data without a symbol is `closed`. Both
may ignore a field: it then keeps its literal content under every valuation,
so nothing can be proved about a step that puts a symbol there. -/
class Fill (α : Type) where
  fill : Valuation → α → α
  closed : α → Bool
  same (x : α) : fill Val.host x = x
  fixed {x : α} (h : closed x = true) (σ : Valuation) : fill σ x = x

export Fill (fill closed)

variable {α β : Type}

/-- Data in which no symbol is tracked. -/
instance (priority := low) literal : Fill α := ⟨fun _ x => x, fun _ => true, fun _ => rfl, fun _ _ => rfl⟩

def fillVal (σ : Valuation) : Val → Val
  | .host name => if (symbolOf? name).isSome then σ name else .host name
  | v => v

def closedVal : Val → Bool
  | .host name => (symbolOf? name).isNone
  | _ => true

instance : Fill Val where
  fill := fillVal
  closed := closedVal
  same v := by cases v <;> simp [fillVal]
  fixed {v} h σ := by
    cases v <;> first | rfl | (simp only [closedVal, Option.isNone_iff_eq_none] at h; simp [fillVal, h])

theorem map_same [Fill α] (xs : List α) : xs.map (fill Val.host) = xs := by
  induction xs with
  | nil => rfl
  | cons x xs ih => rw [List.map_cons, Fill.same, ih]

theorem map_fixed [Fill α] {xs : List α} (h : xs.all closed = true) (σ : Valuation) :
    xs.map (fill σ) = xs := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    simp only [List.all_cons, Bool.and_eq_true] at h
    rw [List.map_cons, Fill.fixed h.1, ih h.2]

instance : Fill (List Val) := ⟨fun σ => List.map (fill σ), fun xs => xs.all closed, map_same, map_fixed⟩

/-- A data property's value. Accessors and names never hold a symbol. -/
def fillProperty (σ : Valuation) : Property → Property
  | .data v w e c => .data (Fill.fill σ v) w e c
  | p => p

instance : Fill (PropertyKey × Property) where
  fill σ e := (e.1, fillProperty σ e.2)
  closed e := match e.2 with
    | .data v _ _ _ => closed v
    | _ => true
  same e := by obtain ⟨k, p⟩ := e; cases p <;> simp [fillProperty, Fill.same]
  fixed {e} h σ := by
    obtain ⟨k, p⟩ := e
    cases p <;> first | rfl | simp [fillProperty, Fill.fixed h]

instance : Fill Obj where
  fill σ o := { o with props := o.props.map (fill σ) }
  closed o := o.props.all closed
  same o := by simp [map_same]
  fixed h σ := by simp [map_fixed h]

instance : Fill Binding where
  fill σ b := { b with value := b.value.map (fill σ) }
  closed b := b.value.all closed
  same b := by obtain ⟨v, m⟩ := b; cases v <;> simp [Fill.same]
  fixed {b} h σ := by
    obtain ⟨v, m⟩ := b
    cases v with
    | none => rfl
    | some v => simp [Fill.fixed (show closed v = true by simpa using h)]

/-- Only the frame that collects arguments may hold a symbol. -/
instance : Fill Machine.Frame where
  fill σ
    | .argTail vs => .argTail (fill σ vs)
    | f => f
  closed
    | .argTail vs => closed vs
    | _ => true
  same f := by cases f <;> simp [Fill.same]
  fixed {f} h σ := by cases f <;> first | rfl | simp [Fill.fixed h]

instance : Fill (List Machine.Frame) := ⟨fun σ => List.map (fill σ), fun xs => xs.all closed, map_same, map_fixed⟩

instance : Fill Machine.Ret where
  fill σ
    | .val v => .val (fill σ v)
    | .vals vs => .vals (fill σ vs)
    | r => r
  closed
    | .val v => closed v
    | .vals vs => closed vs
    | _ => true
  same r := by cases r <;> simp [Fill.same]
  fixed {r} h σ := by cases r <;> first | rfl | simp [Fill.fixed h]

/-- A thrown value never holds a symbol. -/
instance : Fill Machine.Control where
  fill σ
    | .ret r => .ret (fill σ r)
    | c => c
  closed
    | .ret r => closed r
    | _ => true
  same c := by cases c <;> simp [Fill.same]
  fixed {c} h σ := by cases c <;> first | rfl | simp [Fill.fixed h]

instance : Fill Machine.Config where
  fill σ c := (fill σ c.1, fill σ c.2)
  closed c := closed c.1 && closed c.2
  same c := by simp [Fill.same]
  fixed {c} h σ := by
    simp only [Bool.and_eq_true] at h
    simp [Fill.fixed h.1, Fill.fixed h.2]

/-! ## Operations that only pass a value along -/

variable (σ : Valuation)

theorem lookup_fill (props : List (PropertyKey × Property)) (k : PropertyKey) :
    (props.map (fill σ)).lookup k = (props.lookup k).map (fillProperty σ) := by
  induction props with
  | nil => rfl
  | cons e props ih =>
    obtain ⟨key, p⟩ := e
    change (match k == key with | true => some (fillProperty σ p) | false => (props.map (fill σ)).lookup k) = _
    simp only [List.lookup]
    cases k == key <;> simp [ih]

theorem setOwn_fill (props : List (PropertyKey × Property)) (k : PropertyKey) (p : Property) :
    setOwn (props.map (fill σ)) k (fillProperty σ p) = (setOwn props k p).map (fill σ) := by
  have any : (props.map (fill σ)).any (·.1 == k) = props.any (·.1 == k) := by
    simp only [List.any_map]; rfl
  unfold setOwn
  rw [any]
  split
  · simp only [List.map_map]
    refine List.map_congr_left fun e _ => ?_
    obtain ⟨key, q⟩ := e
    change (if key == k then _ else _) = fill σ (if key == k then _ else _)
    split <;> rfl
  · simp only [List.map_append]; rfl

private theorem fields_fill (vs : List Val) (n : Nat) :
    ((vs.map (fill σ)).zipIdx n).map (fun (v, i) => (PropertyKey.str (toString i), Property.data v true true true)) =
      ((vs.zipIdx n).map fun (v, i) => (PropertyKey.str (toString i), Property.data v true true true)).map (fill σ) := by
  induction vs generalizing n with
  | nil => rfl
  | cons v vs ih => simp only [List.map_cons, List.zipIdx_cons, ih]; rfl

theorem arrayObject_fill (vs : List Val) : arrayObject (fill σ vs) = fill σ (arrayObject vs) := by
  refine congrArg (fun ps => ({ arrayObject vs with props := ps } : Obj)) (?_ : _ ++ _ = List.map _ (_ ++ _))
  rw [List.map_append, show (fill σ vs).length = vs.length from List.length_map _]
  exact congrArg (· ++ _) (fields_fill σ vs 0)

private theorem sparse_fill (holes : List Nat) (vs : List Val) (n : Nat) :
    (((vs.map (fill σ)).zipIdx n).filter fun (_, i) => !(holes.contains i)).map
        (fun (v, i) => (PropertyKey.str (toString i), Property.data v true true true)) =
      (((vs.zipIdx n).filter fun (_, i) => !(holes.contains i)).map
        fun (v, i) => (PropertyKey.str (toString i), Property.data v true true true)).map (fill σ) := by
  induction vs generalizing n with
  | nil => rfl
  | cons v vs ih =>
    simp only [List.map_cons, List.zipIdx_cons, List.filter_cons]
    split <;> simp only [List.map_cons, ih] <;> rfl

theorem sparseArrayObject_fill (holes : List Nat) (vs : List Val) :
    sparseArrayObject holes (fill σ vs) = fill σ (sparseArrayObject holes vs) := by
  refine congrArg (fun ps => ({ sparseArrayObject holes vs with props := ps } : Obj)) (?_ : _ ++ _ = List.map _ (_ ++ _))
  rw [List.map_append, show (fill σ vs).length = vs.length from List.length_map _]
  exact congrArg (· ++ _) (sparse_fill σ holes vs 0)

end Debundle.Checker.Footprint
end
