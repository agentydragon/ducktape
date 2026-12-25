module

public import EsmSplit.CoreJS.Machine.Machine

@[expose] public section

namespace CoreJS.NativeRecord

def slot : Name :=
  ":import.meta"

def resolver (id : Nat) :=
  Func.opaque (.fixed "resolve") .method false 1 id 0 [] .world

/-- The resolver is a fresh nonconstructor. Its code identity is private to
the entry record, with no JS binding capabilities. A call runs the common
opaque world with the actual receiver and arguments. -/
def initial (url : String) (id : Nat) : Expr :=
  .obj [.proto .null, .init (.str "url") (.str url), .init (.str "resolve") (.func (resolver id))]

/-- Evaluate the actual initializer in a fresh object region. The surrounding
realm and cells, output, and the arbitrary world's entire state survive. The
result has exactly two own data properties; its resolver captures no cells. -/
theorem initial_heap (url : String) (id : Nat) (vars : List (Name × Addr)) (realm : Array Obj)
    (cells : Array (Array Binding)) (out : Array String) (jobs : Array Job) (host : Host W) (display : Display)
    (errors : Array Val := #[]) :
    let s : State W := ⟨#[realm, #[]], cells, 1, out, jobs, errors, host, display⟩
    let a : Addr := ⟨1, 0⟩
    let f : Addr := ⟨1, 1⟩
    let record : Obj :=
      { proto := none,
        props :=
          [("url", .data (.str url) true true true), ("resolve", .data (.obj f) true true true)] }
    let fn : Obj :=
      { proto := some functionProto
        code := some (.closure (resolver id) ⟨[], .undef, none⟩ [])
        props :=
          [("length", .data (.num (Float.ofNat 1)) false false true),
            ("name", .data (.str "resolve") false false true)] }
    Machine.run 20 (.expr ⟨vars, .undef, none⟩ (initial url id), []) s =
      .ok (.val (.obj a)) { s with heap := #[realm, #[record, fn]] } := by
  -- `rfl` also closes this, but takes about a minute to unfold the machine.
  cbv

end CoreJS.NativeRecord

end
