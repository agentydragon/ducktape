module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.ProgramLink
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Operations
import EsmSplit.CoreJS.HostAdmission

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS

/-- A resolved host identity is a value, not another global lookup. Two
sequence nodes preserve the cost of evaluating the receiver and key. -/
@[expose] def padded (v : HostValue) : Expr :=
  .seq .undef (.seq .undef (match v with
    | .number bits => .num (Float.ofBits bits)
    | .identity name => .host name
    | .undef => .undef))

/-- The exact descriptor or native constructor selected by projection. The
replacement costs the same fuel as the original expression. -/
inductive Replacement (ps : List HostPromise) : Expr → Expr → Prop where
  | descriptor (d : StableIntrinsic) (mem : d ∈ HostPromise.intrinsics ps) (direct : d.DirectRead) :
      Replacement ps d.readExpr (padded d.property.value)
  | regexp {text : JSString} {data : RegExpData}
      (read : ∀ w, HostPromise.Worlds ps w → w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp))
      (valid : regexpConstructorData [.str text] = .ok data) :
      Replacement ps (.new (.prim (.globalRef "RegExp") []) [.str text]) (.seq .undef (.seq .undef (.regexp data)))

private def initializer? (ps : List HostPromise) (e : Expr) :
    Option ((r : Expr) × PLift (Replacement ps e r)) :=
  match e with
  | .new (.prim (.globalRef "RegExp") []) [.str text] =>
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => do
      let ⟨read⟩ ← HostPromise.observedBinding? ps "RegExp" IntrinsicName.regExp
      return ⟨.seq .undef (.seq .undef (.regexp data)), ⟨.regexp read h⟩⟩
  | .get (.prim (.globalRef binding) []) (.str key) =>
    (HostPromise.intrinsics ps).attach.findSome? fun ⟨d, mem⟩ => do
      let ⟨same⟩ ← d.readMatch (.get (.prim (.globalRef binding) []) (.str key))
      let ⟨direct⟩ ← d.directRead?
      return ⟨padded d.property.value, ⟨by rw [same]; exact .descriptor d mem direct⟩⟩
  | _ => none

inductive ProjectedRow (ps : List HostPromise) : LinkedUnit → LinkedUnit → Prop where
  | keep (u) : ProjectedRow ps u u
  | decl {id kind name env e r} (rhs : Replacement ps e r) :
      ProjectedRow ps (id, .decl kind name e, env) (id, .decl kind name r, env)

inductive ProjectionRows (ps : List HostPromise) : List LinkedUnit → List LinkedUnit → Prop where
  | nil : ProjectionRows ps [] []
  | cons {u v us vs} (first : ProjectedRow ps u v) (rest : ProjectionRows ps us vs) :
      ProjectionRows ps (u :: us) (v :: vs)

private def project (ps : List HostPromise) (u : LinkedUnit) :
    (v : LinkedUnit) × PLift (ProjectedRow ps u v) :=
  match u with
  | (id, .decl kind name e, env) =>
    match initializer? ps e with
    | some ⟨r, ⟨same⟩⟩ => ⟨_, ⟨.decl same⟩⟩
    | none => ⟨_, ⟨.keep _⟩⟩
  | other => ⟨_, ⟨.keep other⟩⟩

def projected (ps : List HostPromise) (us : List LinkedUnit) :=
  us.map fun u => (project ps u).1

/-- A filtered constructor cannot be recovered by the projected retry.
Other rows may still project on either side of this declaration. -/
theorem projected_after_write (ps : List HostPromise) {written : List HostRef}
    (hit : HostRef.binding "RegExp" ∈ written) (pre post : List LinkedUnit)
    (id : Nat) (kind : DeclKind) (x : Name) (text : JSString) (env : Env) :
    let filtered := (HostPromise.withoutReads written ps).1
    let ctor : LinkedUnit := (id, .decl kind x (.new (.prim (.globalRef "RegExp") []) [.str text]), env)
    projected filtered (pre ++ ctor :: post) =
      projected filtered pre ++ ctor :: projected filtered post := by
  have miss : initializer? (HostPromise.withoutReads written ps).1
      (.new (.prim (.globalRef "RegExp") []) [.str text]) = none := by
    rw [initializer?]
    split
    · rfl
    · rw [HostPromise.observedBinding_after_write ps _ IntrinsicName.regExp hit]
      rfl
  simp only [projected, List.map_append, List.map_cons, project, miss]

/-- The row witnesses come from the same map that supplies the replay
input. The audit receives them without matching descriptors again. -/
theorem projectedRows (ps : List HostPromise) (us : List LinkedUnit) :
    ProjectionRows ps us (projected ps us) := by
  induction us with
  | nil => exact .nil
  | cons u us ih => exact .cons (project ps u).2.down ih

end EsmSplit.Approaches.Operations.StableRead

end
