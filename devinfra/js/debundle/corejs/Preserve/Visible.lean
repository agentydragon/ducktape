module

public import CoreJS.Heap.Graph

@[expose] public section

/-!
# Values whose heap references stay in visible regions

`Visible V a` says that every object and binding `a` refers to lies in a region that `V` accepts. A type without an
instance of its own holds no reference (`HasVisible.data`). A forgotten instance only makes proofs fail: nothing can
then be concluded about a reference taken out of such a value.
-/

namespace CoreJS

variable {W : World}

class HasVisible (α : Type) where
  visible : (Nat → Prop) → α → Prop
  all : ∀ a, visible (fun _ => True) a

/-- Plain data. -/
instance (priority := low) HasVisible.data {α : Type} : HasVisible α := ⟨fun _ _ => True, fun _ => trivial⟩

def Visible {α : Type} [i : HasVisible α] (V : Nat → Prop) (a : α) : Prop := i.visible V a

theorem Visible.all {α : Type} [i : HasVisible α] (a : α) : Visible (fun _ => True) a := i.all a

/-- Values of this type hold no reference. -/
class Plain (α : Type) [HasVisible α] : Prop where
  visible : ∀ (V : Nat → Prop) (a : α), Visible V a

@[simp, grind =] theorem visible_plain {α : Type} [HasVisible α] [Plain α] {V : Nat → Prop} {a : α} :
    Visible V a ↔ True := iff_true_intro (Plain.visible V a)

instance {α : Type} : @Plain α .data := @Plain.mk α .data fun _ _ => trivial

/-- A type whose references `nodes` lists. -/
abbrev HasVisible.ofNodes {α : Type} (nodes : α → List HeapNode) : HasVisible α :=
  ⟨fun V a => ∀ node ∈ nodes a, V node.addr.region, fun _ _ _ => trivial⟩

section containers

variable {α β : Type} [HasVisible α] [HasVisible β] {V : Nat → Prop}

instance : HasVisible Addr := ⟨fun V a => V a.region, fun _ => trivial⟩
instance : HasVisible (Option α) := ⟨fun V o => ∀ a ∈ o, Visible V a, fun _ a _ => .all a⟩
instance : HasVisible (List α) := ⟨fun V l => ∀ a ∈ l, Visible V a, fun _ a _ => .all a⟩
instance : HasVisible (Array α) := ⟨fun V l => ∀ a ∈ l, Visible V a, fun _ a _ => .all a⟩
instance : HasVisible (α × β) := ⟨fun V p => Visible V p.1 ∧ Visible V p.2, fun _ => ⟨.all _, .all _⟩⟩
instance : HasVisible (Except α β) :=
  ⟨fun V e => match e with | .ok b => Visible V b | .error a => Visible V a, fun e => by cases e <;> exact .all _⟩

/-- A function keeps references visible. -/
instance : HasVisible (α → β) := ⟨fun V f => ∀ a, Visible V a → Visible V (f a), fun _ _ _ => .all _⟩

instance [Plain β] : Plain (α → β) := ⟨fun V _ _ _ => Plain.visible V _⟩
instance [Plain α] : Plain (Option α) := ⟨fun V _ a _ => Plain.visible V a⟩
instance [Plain α] : Plain (List α) := ⟨fun V _ a _ => Plain.visible V a⟩
instance [Plain α] : Plain (Array α) := ⟨fun V _ a _ => Plain.visible V a⟩
instance [Plain α] [Plain β] : Plain (α × β) := ⟨fun V _ => ⟨Plain.visible V _, Plain.visible V _⟩⟩
instance [Plain α] [Plain β] : Plain (Except α β) :=
  ⟨fun V e => match e with | .ok b => (Plain.visible V b :) | .error a => (Plain.visible V a :)⟩

theorem visible_function {f : α → β} : Visible V f ↔ ∀ a, Visible V a → Visible V (f a) := .rfl
grind_pattern visible_function => Visible V f

@[simp, grind =] theorem visible_addr {a : Addr} : Visible V a ↔ V a.region := .rfl
@[simp, grind =] theorem visible_none : Visible V (none : Option α) ↔ True := by simp [Visible, HasVisible.visible]
@[simp, grind =] theorem visible_some {a : α} : Visible V (some a) ↔ Visible V a := by
  simp [Visible, HasVisible.visible]
@[simp, grind =] theorem visible_nil : Visible V ([] : List α) ↔ True := by simp [Visible, HasVisible.visible]
@[simp, grind =] theorem visible_cons {a : α} {l : List α} : Visible V (a :: l) ↔ Visible V a ∧ Visible V l := by
  simp [Visible, HasVisible.visible]
@[simp, grind =] theorem visible_append {l l' : List α} : Visible V (l ++ l') ↔ Visible V l ∧ Visible V l' := by
  simp only [Visible, HasVisible.visible, List.mem_append]; grind
@[simp, grind =] theorem visible_pair {a : α} {b : β} : Visible V (a, b) ↔ Visible V a ∧ Visible V b := .rfl
@[simp, grind =] theorem visible_ok {b : β} : Visible V (.ok b : Except α β) ↔ Visible V b := .rfl
@[simp, grind =] theorem visible_error {a : α} : Visible V (.error a : Except α β) ↔ Visible V a := .rfl

theorem visible_option {o : Option α} : Visible V o ↔ ∀ a, o = some a → Visible V a := .rfl
theorem visible_list {l : List α} : Visible V l ↔ ∀ a ∈ l, Visible V a := .rfl
theorem visible_array {l : Array α} : Visible V l ↔ ∀ a ∈ l, Visible V a := .rfl

theorem Visible.fst {p : α × β} (h : Visible V p) : Visible V p.1 := h.1
theorem Visible.snd {p : α × β} (h : Visible V p) : Visible V p.2 := h.2
grind_pattern Visible.fst => Visible V p, p.1
grind_pattern Visible.snd => Visible V p, p.2

end containers

/-! ## The machine's types -/

instance : HasVisible Val := .ofNodes Val.nodes
instance : HasVisible Env := .ofNodes Env.nodes
instance : HasVisible Flow := .ofNodes Flow.nodes
instance : HasVisible Ref := .ofNodes Ref.nodes
instance : HasVisible IteratorCursor := .ofNodes IteratorCursor.nodes
instance : HasVisible Machine.Frame := .ofNodes Frame.nodes
instance : HasVisible Code := .ofNodes Code.nodes
instance : HasVisible Property := .ofNodes Property.nodes
instance : HasVisible PromiseCapability := .ofNodes PromiseCapability.nodes
instance : HasVisible PromiseReaction := .ofNodes PromiseReaction.nodes
instance : HasVisible PromiseSlot := .ofNodes PromiseSlot.nodes
instance : HasVisible ProxySlots := .ofNodes ProxySlots.nodes
instance : HasVisible SuspendedStart := .ofNodes SuspendedStart.nodes
instance : HasVisible Obj := .ofNodes Obj.nodes
instance : HasVisible Binding := .ofNodes Binding.nodes

end CoreJS

end
