module

public import Operations.SourceEvidenceReplay
public import Operations.SourcePresentation

public section

namespace EsmSplit.Approaches.Operations.StartupPresentation

open CoreJS ModuleFiles CallableReceiver

/-- One lexical site, chosen before execution. The stage can veto but
cannot supply the spelling. There is no table of previous call results. -/
structure Evidence (p : Plan) (tree : Readback) (key : SourcePresentation.Key) where
  realized : GraphRealization.Realized p.input p.initial p.final p.ops tree
  text : String
  derived : SourcePresentation.expected? p .final key = some text
  bounded : CallablePromotion.Bounded [(key, text)]
  input : CallableSource.Location
  output : CallableSource.Location
  located : CallableSource.locations? p.input p.initial p.final tree key.1 = some (input, output)
  raw : CallableSource.raw? output key.1 key.2 = some text

def prepare (p : Plan) (tree : Readback) (key : SourcePresentation.Key) :
    Except String (Evidence p tree key) := do
  let ⟨checked⟩ ← GraphRealization.check p.input p.initial p.final tree
  match derived : SourcePresentation.expected? p .final key with
  | none => throw "missing input presentation"
  | some text =>
    let ⟨bounded⟩ ← CallablePromotion.bounds [(key, text)]
    match located : CallableSource.locations? p.input p.initial p.final tree key.1 with
    | none => throw "missing physical source"
    | some (src, dst) =>
      if exactText : CallableSource.raw? dst key.1 key.2 = some text then
        return ⟨checked.strict p.initialized p.moved, text, derived, bounded, src, dst, located, exactText⟩
      else throw "physical presentation mismatch"

variable {W : World} {p : Plan} {tree : Readback} {key : SourcePresentation.Key}

/-- Intercept only the actual intrinsic at a returned call. All other
callees, including own toString overrides, keep the stock recursive route. -/
def dispatch (v : Option (Evidence p tree key)) (n : Nat) : Call W :=
  fun callee this args s =>
    let ordinary := RecursiveSource.call (W := W) (p := p) (tree := tree) none n
    match v with
    | some evidence =>
      if n > 0 ∧ callee = .obj functionToString then
        match this with
        | .obj addr =>
          if s.display = p.final.startupDisplay ∧ SourcePresentation.authentic s = true ∧
              keyAt? s addr = some key then .ok (.str evidence.text) s
          else .unknown (.model "unverified startup receiver") s
        | _ => .unknown (.model "non-object startup receiver") s
      else ordinary callee this args s
    | none => ordinary callee this args s

/-- At the intrinsic, the current closure selects the site. No argument
or external string can redirect a live read to a different declaration. -/
theorem dispatch_at (v : Evidence p tree key) {s : State W} {addr : Addr}
    (shown : s.display = p.final.startupDisplay) (method : SourcePresentation.authentic s = true)
    (site : keyAt? s addr = some key) (n : Nat) (args : List Val) :
    dispatch (some v) (n + 1) (.obj functionToString) (.obj addr) args s = .ok (.str v.text) s := by
  simp [dispatch, shown, method, site]

theorem dispatch_wrongOrigin (v : Evidence p tree key) {s : State W} {addr : Addr}
    (wrong : keyAt? s addr ≠ some key) (n : Nat) (args : List Val) :
    dispatch (some v) (n + 1) (.obj functionToString) (.obj addr) args s =
      .unknown (.model "unverified startup receiver") s := by
  simp [dispatch, wrong]

theorem dispatch_exact (v : Evidence p tree key) {n this args} {s : State W} {value t}
    (ok : dispatch (some v) (n + 1) (.obj functionToString) this args s = .ok value t) :
    t = s ∧ s.display = p.final.startupDisplay ∧
    (∃ method, s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString)) ∧
    (∃ addr o f env fields, this = .obj addr ∧ s.objAt addr = some o ∧ o.proxy = none ∧
      o.code = some (.closure f env fields) ∧ f.kind = .normal ∧ f.sourceSite = some key) ∧
    value = .str v.text ∧ SourcePresentation.expected? p .final key = some v.text ∧
    ∃ src dst, CallableSource.locations? p.input p.initial p.final tree key.1 =
      some (src, dst) ∧ CallableSource.raw? dst key.1 key.2 = some v.text := by
  simp only [dispatch, Nat.succ_pos, and_self, ↓reduceIte] at ok
  cases this <;> try contradiction
  case obj addr =>
    simp only at ok
    split at ok
    · rename_i valid
      obtain ⟨shown, auth, site⟩ := valid
      obtain ⟨o, f, env, fields, live⟩ := keyAt_closure site
      simp only [Res.ok.injEq] at ok
      refine ⟨ok.2.symm, shown, ?_, ⟨addr, o, f, env, fields, rfl, live⟩, ok.1.symm, v.derived, _, _, v.located, v.raw⟩
      unfold SourcePresentation.authentic at auth
      split at auth
      · rename_i method found
        split at auth
        · rename_i id plain code
          exact ⟨method, found, plain, by rw [code, eq_of_beq auth]⟩
        · contradiction
      · contradiction
    · contradiction

open LiveClosureSource

/-- Enter the existing expression rule only for a single returned expression.
Three ticks pay for the statement list, return and root expression. -/
private def body (next : Call W) (fuel : Nat) (env : Env) : List CoreJS.Stmt → M W Flow
  | [.ret e] =>
    match fuel with
    | n + 3 => continueBody (Flow.ret <$> callSite next n env e) (execStmts (n + 2) env [])
    | _ => execStmts fuel env [.ret e]
  | ss => execStmts fuel env ss

private theorem body_stock (n : Nat) :
    body (W := W) (callFn (n - 3)) n = execStmts n := by
  funext env ss
  unfold body
  split
  · split
    · simp only [Nat.succ_sub_succ_eq_sub, Nat.sub_zero, callSite_stock, execStmts, execStmt]
    · rfl
  · rfl

/-- One helper level below a const initializer. Keep ordinary closure
selection, parameter binding, proxy resolution and method lookup. -/
def invoke (v : Option (Evidence p tree key)) : Nat → Call W
  | 0 => callFn 0
  | n + 1 => fun callee this args =>
    match callee with
    | .obj _ => dispatchCall (fun x => x)
      (fun f => runLocalCall (callFn n)
        (if f.kind = .normal then body (dispatch v (n - 3)) n else execStmts n) f)
      (converse n) callee this args
    | _ => callFn (n + 1) callee this args

/-- Physical files can veto the input presentation. Two valid readbacks
of the same plan and site induce exactly the same call semantics. -/
theorem invoke_unique {other : Readback} (v : Evidence p tree key) (u : Evidence p other key) :
    invoke (W := W) (some v) = invoke (some u) := by
  have text := Option.some.inj (v.derived.symm.trans u.derived)
  have same : dispatch (W := W) (some v) = dispatch (some u) := by
    funext n callee this args s
    simp only [dispatch, text, RecursiveSource.call_stock]
  funext n
  cases n <;> simp only [invoke, same]

theorem run_stock (W : World) (d : Display) (n : Nat) (program : Program) :
    run (invoke (p := p) (tree := tree) (key := key) none) d n program =
      runProgram W d n program := by
  have disabled (m : Nat) :
      dispatch (W := W) (p := p) (tree := tree) (key := key) none m = callFn m := by
    funext callee this args s
    simp only [dispatch, RecursiveSource.call_stock]
  have same : invoke (W := W) (p := p) (tree := tree) (key := key) none = callFn := by
    funext m callee this args
    cases m with
    | zero => rfl
    | succ m =>
      cases callee <;> simp only [invoke, disabled, body_stock, ite_self] <;> rfl
  rw [same]
  exact LiveClosureSource.run_stock _ d n program

structure Checked (p : Plan) (tree : Readback) (key : SourcePresentation.Key) (fuel : Nat) where
  evidence : Evidence p tree key
  state : State World.probe
  original : run (invoke (some evidence)) p.final.startupDisplay fuel p.initial.installed = .ok () state
  staged : run (invoke (some evidence)) p.final.startupDisplay fuel p.final.layout.installed = .ok () state

def check (p : Plan) (tree : Readback) (key : SourcePresentation.Key) (fuel : Nat) :
    Except String (Checked p tree key fuel) := do
  let v ← prepare p tree key
  match hd : GraphRealization.decode p.input p.final tree >>=
      (LinkedInput.installTemplates · p.final.templates) with
  | .error why => throw why
  | .ok program =>
    let execute := run (invoke (W := World.probe) (some v)) p.final.startupDisplay fuel
    let ⟨state, left, right⟩ ← SourceEvidenceReplay.agree (execute p.initial.installed) (execute program)
    return ⟨v, state, left, by rw [Except.ok.inj (v.realized.installed.symm.trans hd)]; exact right⟩

/-- Finite probe equality, conditional on this physical readback. It is
neither arbitrary-world preservation nor a claim that every run reads. -/
theorem Checked.normal {fuel} (c : Checked p tree key fuel) :
    (GraphRealization.decode p.input p.final tree >>= (LinkedInput.installTemplates · p.final.templates)) =
      .ok p.final.layout.installed ∧
    SourcePresentation.expected? p .final key = some c.evidence.text ∧
    ∀ program ∈ [p.initial.installed, p.final.layout.installed],
      run (invoke (some c.evidence)) p.final.startupDisplay fuel program = .ok () c.state := by
  refine ⟨c.evidence.realized.installed, c.evidence.derived, ?_⟩
  intro program mem
  simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
  rcases mem with rfl | rfl
  · exact c.original
  · exact c.staged

end EsmSplit.Approaches.Operations.StartupPresentation

end
