module

public import EsmSplit.CoreJS.FunctionEntry
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Operations

@[expose] public section

/-! The factory enters a normal function and allocates its parameter
before the RegExp object. Each evaluator proves its own constructor lookup
and execution cost. -/

namespace CoreJS.RegExpFactory

variable {w : World}

def body (p : Name) : Expr :=
  .new (.prim (.globalRef "RegExp") []) [.var p]

def factory (label : DisplayName) (self : Bool) (p : Name) (site : Option (Nat × Nat)) : Func :=
  .mk label .normal self [p] [.ret (body p)] site

/-- The live binding and heap object justify this exact factory shape.
Only the two addresses are needed to check interference. -/
structure Callee (s : State w) (env : Env) (f : Name) where
  src : Addr
  fn : Addr
  linked : env.vars.lookup f = some src
  binding : ∃ mutability, s.cellAt src = some ⟨some (.obj fn), mutability⟩
  closure : ∃ o label self p site closed,
    s.objAt fn = some o ∧ o.proxy = none ∧
    o.code = some (.closure (factory label self p site) closed []) ∧
    "arguments" ∉ freeStmts [.ret (body p)] ∧ newTargetName ∉ freeStmts [.ret (body p)]

def callee? (s : State w) (env : Env) (f : Name) : Option (Callee s env f) := do
  let some src := (env.vars.lookup f).attach | none
  match binding : s.cellAt src.val with
  | some ⟨some (.obj fn), mutability⟩ =>
    let some o := (s.objAt fn).attach | none
    match plain : o.val.proxy, code : o.val.code with
    | none, some (.closure (.mk label .normal self [p] [.ret
        (.new (.prim (.globalRef "RegExp") []) [.var x])] site) closed []) =>
      if ok : x = p ∧ "arguments" ∉ freeStmts [.ret (body p)] ∧
          newTargetName ∉ freeStmts [.ret (body p)] then
        return ⟨src.val, fn, src.property, ⟨mutability, binding⟩, by
          obtain ⟨rfl, noArgs, noTarget⟩ := ok
          exact ⟨o.val, label, self, _, site, closed, o.property, plain, code, noArgs, noTarget⟩⟩
      else none
    | _, _ => none
  | _ => none

theorem enter (closed : Env) (label : DisplayName) (self : Bool) (p : Name)
    (site : Option (Nat × Nat)) (text : JSString)
    (noArgs : "arguments" ∉ freeStmts [.ret (body p)])
    (noTarget : newTargetName ∉ freeStmts [.ret (body p)]) :
    enterFunction (W := w) (factory label self p site) closed .undef [.str text] =
      (newCell { value := some (.str text), mutable := true } >>= fun c =>
        pure { closed with this := .undef, vars := (p, c) :: closed.vars }) := by
  simpa [factory] using FunctionEntry.simpleParameter label self p [.ret (body p)] site closed (.str text)
    (by simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noArgs)
    (by simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noTarget)
    (by simp [varNamesOf, Stmt.varNames]) (by simp [body, lexDecls])
    (by simp [body, funDecls])

def allocate (text : JSString) (data : RegExpData) : M w Val := do
  let _ ← newCell { value := some (.str text), mutable := true }
  let a ← alloc (regexpObject data)
  pure (.obj a)

end CoreJS.RegExpFactory

end
