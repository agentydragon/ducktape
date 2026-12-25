module

@[expose] public section

namespace EsmSplit.LocationOrder

/-- Exclusive candidate-position bounds: zero means no prior access. -/
structure Frontier where
  access : Nat := 0
  writer : Nat := 0

def Frontier.permits (f : Frontier) (p : Nat) (write : Bool) : Bool :=
  decide ((if write then f.access else f.writer) ≤ p)

def Frontier.record (f : Frontier) (p : Nat) (write : Bool) : Frontier :=
  ⟨max f.access (p+1), if write then max f.writer (p+1) else f.writer⟩

/-- Coalesce all touches of this location by one row before testing it.
In particular a read followed by a write of that row counts as one write. -/
theorem Frontier.record_coalesce (f : Frontier) (p : Nat) (a b : Bool) :
    (f.record p a).record p b = f.record p (a || b) := by
  cases a <;> cases b <;> simp [record, Nat.max_assoc]

theorem Frontier.permits_record (f : Frontier) (p q : Nat) (a b : Bool) :
    (f.record p a).permits q b = true ↔
      f.permits q b = true ∧ ((a || b) = true → p < q) := by
  cases a <;> cases b <;> simp [record, permits, Nat.max_le, Nat.lt_iff_add_one_le]

variable {ι : Type u} (pos : ι → Nat) (writes : ι → Bool)

/-- Source order, once per occurrence that touches this location. Rank
lookup belongs to the caller's checked permutation; no pair list is built. -/
def scanFrom (f : Frontier) : List ι → Bool
  | [] => true
  | x :: xs => f.permits (pos x) (writes x) &&
      scanFrom (f.record (pos x) (writes x)) xs

theorem scanFrom_iff (f : Frontier) (xs : List ι) :
    scanFrom pos writes f xs = true ↔
      (∀ x ∈ xs, f.permits (pos x) (writes x) = true) ∧
      xs.Pairwise (fun a b => (writes a || writes b) = true → pos a < pos b) := by
  induction xs generalizing f with
  | nil => simp [scanFrom]
  | cons x xs ih =>
    simp [scanFrom, ih, Frontier.permits_record, List.pairwise_cons, forall_and,
      and_assoc, and_left_comm, and_comm]

def scan := @scanFrom ι pos writes {}

theorem scan_iff_pairwise (xs : List ι) :
    scan pos writes xs = true ↔
      xs.Pairwise (fun a b => (writes a || writes b) = true → pos a < pos b) := by
  have init (x : ι) : ({} : Frontier).permits (pos x) (writes x) = true := by
    cases writes x <;> simp [Frontier.permits, *]
  simpa [scan, init] using scanFrom_iff pos writes {} xs

end EsmSplit.LocationOrder
end
