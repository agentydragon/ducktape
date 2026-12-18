module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.InteractivePath
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.OrderedRows

@[expose] public section

/-! Linked paths. A plan lists the number of intervening executable
units before each selected site. It supplies no values or states. -/

namespace CoreJS.InteractivePath.Schedule

open LinkedBehavior

variable {W : World}

def dispatch (n : Nat) : Event → M W Val
  | .call f receiver args => callFn (n + 1) f receiver args
  | .get receiver (.str key) => getProp (callFn (n + 1)) receiver (.str (.text key))
  | .get receiver (.symbol id) => getProp (callFn (n + 1)) receiver (.symbol id)

def answer (n : Nat) (e : Event) : Reply → M W Val := supply (dispatch n e)

/-- Every selected expression must factor its ordinary evaluation into
operand evaluation and the production action on exactly those operands. -/
structure Operand (W : World) (n : Nat) (env : Env) (expr : Expr) where
  get : M W Event
  run : evalExpr (n + 2) env expr = get >>= dispatch n

def operand (W : World) (n : Nat) (env : Env) : (expr : Expr) → Option (Operand W n env expr)
  | .call f args =>
    some ⟨(do
      let callee ← evalExpr (n + 1) env f
      let values ← evalArgs (n + 1) env args
      pure (.call callee .undef values)), by
        simp only [evalExpr, directExprCall, bind_assoc, pure_bind, dispatch]⟩
  | .get obj (.str (.text key)) =>
    some ⟨(do
      let receiver ← evalExpr (n + 1) env obj
      pure (.get receiver (.str key))), by
        simp only [evalExpr, readProperty, bind_assoc, pure_bind, dispatch]⟩
  | _ => none

/-- A call can be a statement or a binding initializer. Only a normal
reply assigns the result and restores the caller's region. -/
structure Site (W : World) (n : Nat) (u : LinkedUnit) where
  get : M W Event
  resume : Val → M W Flow
  run : runUnit (n + 3) u.env u.id u.stmt =
    (get >>= fun e => dispatch n e >>= resume)

def enter (id : Nat) : M W Unit := modifyState fun s => { s with region := id + 1 }

def leaveSite : M W Flow := do
  modifyState fun s => { s with region := 0 }
  pure .normal

def site (W : World) (n : Nat) : (u : LinkedUnit) → Option (Site W n u)
  | (id, .decl .const x expr, env) => do
    let op ← operand W n env expr
    return ⟨enter id >>= fun _ => op.get, (fun v => initVar env x v >>= fun _ => leaveSite), by
      simp only [LinkedUnit.env, LinkedUnit.id, runUnit, inRegion, execStmt,
        op.run, enter, leaveSite, bind_assoc, pure_bind]⟩
  | (id, .expr expr, env) => do
    let op ← operand W n env expr
    return ⟨enter id >>= fun _ => op.get, (fun _ => leaveSite), by
      simp only [LinkedUnit.env, LinkedUnit.id, runUnit, inRegion, execStmt,
        op.run, enter, leaveSite, bind_assoc, pure_bind]⟩
  | _ => none

/-- Factor one recursive-evaluator site, keeping its own operand and
dispatch fuel. The shared traversal chooses replies and runs the remainder. -/
def inspectSite (n : Nat) (us : List LinkedUnit) (s : State W) (skip : Nat) :
    Except String (SegmentExit (runUnits (n+3)) us s) := do
  match shape : us.drop skip with
  | [] => throw "missing interaction site"
  | u :: tail =>
    let some cut := site W n u | throw "unsupported interaction site"
    let get := runUnits (n+3) (us.take skip) >>= fun _ => cut.get
    let resume := fun (reply : M W Val) => reply >>= fun v => cut.resume v >>= fun _ => pure ()
    have ran : runUnits (n+3) us s =
        (get >>= fun e => resume (dispatch n e) >>= fun _ => runUnits (n+3) tail) s := by
      have pieces := (List.take_append_drop skip us).symm.trans (congrArg (us.take skip ++ ·) shape)
      conv => lhs; rw [pieces]
      rw [OrderedRows.append (runUnits (W := W) (n+3)) (execStmt (n+3)) (fun _ _ => rfl) rfl]
      have one : runUnits (W := W) (n+3) (u :: tail) =
          (runUnit (n+3) u.env u.id u.stmt >>= fun _ => runUnits (n+3) tail) := by
        obtain ⟨_, _, _⟩ := u; rfl
      simp only [one, cut.run, get, resume, bind_assoc, pure_bind]
    match got : get s with
    | .ok e t => return .ask ⟨e, t, dispatch n e, tail, resume, by simpa only [M.bind_apply, got] using ran⟩
    | .throw e t => return .ended (.throw e t) (by simpa only [M.bind_apply, got] using ran)
    | .fuel => return .ended .fuel (by simpa only [M.bind_apply, got] using ran)
    | .unknown why t => return .ended (.unknown why t) (by simpa only [M.bind_apply, got] using ran)
    | .violated p => return .ended (.violated p) (by simpa only [M.bind_apply, got] using ran)

def build (n : Nat) := traverse (runUnits (W := W) (n+3)) (inspectSite n)

theorem build_runs {n plan us} {s : State W} {result}
    (h : Runs (build n plan us s) result) : runUnits (n+3) us s = result := traverse_runs h

variable {p q : Program} {d : Display}

def path (link : CheckedLink p W d) (n : Nat) (plan : List Nat) : Tree W :=
  build n plan (unitsOf link.linked) link.ready

theorem path_runs {link : CheckedLink p W d} {n plan r}
    (h : Runs (path link n plan) r) : runProgram W d (n + 3) p = r := by
  simp only [runProgram, M.bind_apply, link.equation]
  exact build_runs h

structure Certificate (p q : Program) (W : World) (d : Display) (n : Nat)
    (left right : List Nat) (answers : Event → List Reply) (globals : List Val) where
  source : CheckedLink p W d
  target : CheckedLink q W d
  names : List (Name × Addr)
  sourceExports : exports W p = some names
  targetExports : ∃ ns, exports W q = some ns ∧ names.Perm ns
  related : Related (protocol answers globals (names.map Prod.snd))
    (path source n left) (path target n right)

variable {n : Nat} {left right : List Nat} {answers : Event → List Reply} {globals : List Val}

theorem Certificate.equivalent (cert : Certificate p q W d n left right answers globals) :
    Interaction.Equivalent (protocol answers globals (cert.names.map Prod.snd)).contract step step
      (path cert.source n left) (path cert.target n right) :=
  cert.related.equivalent

theorem Certificate.production (cert : Certificate p q W d n left right answers globals) :
    Related (protocol answers globals (cert.names.map Prod.snd))
      (.finish (runProgram W d (n + 3) p)) (.finish (runProgram W d (n + 3) q)) := by
  obtain ⟨x, y, hx, hy, ends⟩ := productionBranch cert.related
  rw [path_runs hx, path_runs hy]
  exact ends

def certify (p q : Program) (W : World) (d : Display) (n : Nat)
    (left right : List Nat) (answers : Event → List Reply) (globals : List Val)
    (compare : Compare W) :
    Except String (Certificate p q W d n left right answers globals) := do
  let source := (← checkLink p).forWorld W d
  let target := (← checkLink q).forWorld W d
  checkExported (exports W p) (exports W q) (max left.length right.length) compare answers globals
    (fun _ => path source n left) (fun _ => path target n right) (fun names hs ht pair =>
      ⟨source, target, names, hs, ht, pair⟩)

end CoreJS.InteractivePath.Schedule

end
