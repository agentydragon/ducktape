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

inductive Reply where
  | production
  | returned (v : Primitive)
  | raised (v : Primitive)

abbrev Tree (W : World) := Path W Reply Unit

def dispatch (n : Nat) : Event → M W Val
  | .call f receiver args => callFn (n + 1) f receiver args
  | .get receiver (.str key) => getProp (callFn (n + 1)) receiver (.str (.text key))
  | .get receiver (.symbol id) => getProp (callFn (n + 1)) receiver (.symbol id)

def answer (n : Nat) (e : Event) : Reply → M W Val
  | .production => dispatch n e
  | .returned v => pure v.val
  | .raised v => throwVal v.val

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

def follow {α : Type} (m : M W α) (k : α → State W → Tree W) (s : State W) : Tree W :=
  match m s with
  | .ok a t => k a t
  | .throw v t => .finish (.throw v t)
  | .unknown why t => .finish (.unknown why t)
  | .fuel => .finish .fuel
  | .violated promise => .finish (.violated promise)

/-- A bad plan refuses. A real throw from the prefix finishes that branch,
without fabricating any still-unreached requests. -/
def build (n : Nat) : List Nat → List LinkedUnit → State W → Tree W
  | [], us, s => .finish (runUnits (n + 3) us s)
  | skip :: plan, us, s =>
    match us.drop skip with
    | [] => .finish (.unknown (.model "missing interaction site") s)
    | u :: tail =>
      match site W n u with
      | none => .finish (.unknown (.model "unsupported interaction site") s)
      | some cut =>
        follow (runUnits (n + 3) (us.take skip) >>= fun _ => cut.get) (fun e t =>
          .ask e t fun r => some (follow (answer n e r >>= cut.resume)
            (fun _ => build n plan tail) t)) s

/-- Only paths ending normally or in a modeled user throw can witness
the ordinary execution. Invalid plans and unresolved branches have no rule. -/
inductive Runs : Tree W → Res W Unit → Prop where
  | ok {s} : Runs (.finish (.ok () s)) (.ok () s)
  | raised {v : Val} {s} (user : v.engineError = false) : Runs (.finish (.throw v s)) (.throw v s)
  | ask {e s k next result} (hit : k Reply.production = some next) (tail : Runs next result) :
      Runs (.ask e s k) result

private theorem follow_runs {α : Type} {s : State W} {m : M W α} {k : α → State W → Tree W}
    {result : Res W Unit} (h : Runs (follow m k s) result)
    (suffix : α → M W Unit)
    (resumeProof : ∀ a t, Runs (k a t) result → suffix a t = result) :
    (m >>= suffix) s = result := by
  rw [M.bind_apply]
  unfold follow at h
  cases hm : m s <;> rw [hm] at h
  · exact resumeProof _ _ h
  all_goals cases h <;> rfl

theorem build_runs {n plan us} {s : State W} {result}
    (h : Runs (build n plan us s) result) : runUnits (n + 3) us s = result := by
  induction plan generalizing us s with
  | nil =>
    rw [build] at h
    generalize runUnits (n + 3) us s = r at h ⊢
    cases h <;> rfl
  | cons skip plan ih =>
    rw [build] at h
    cases shape : us.drop skip with
    | nil => rw [shape] at h; cases h
    | cons u tail =>
      simp only [shape] at h
      cases selected : site W n u with
      | none => simp only [selected] at h; cases h
      | some cut =>
        simp only [selected] at h
        have pieces : us = us.take skip ++ u :: tail := by
          conv => lhs; rw [← List.take_append_drop skip us, shape]
        have splitRows := OrderedRows.append (runUnits (W := W) (n + 3)) (execStmt (n + 3))
          (fun _ _ => rfl) rfl (us.take skip) (u :: tail)
        conv => lhs; rw [pieces, splitRows]
        have splitUnit : runUnits (W := W) (n + 3) (u :: tail) =
            (runUnit (n + 3) u.env u.id u.stmt >>= fun _ => runUnits (n + 3) tail) := by
          obtain ⟨_, _, _⟩ := u; rfl
        rw [splitUnit, cut.run]
        simp only [bind_assoc]
        have applyStep := follow_runs h
          (fun e => (dispatch n e >>= cut.resume) >>= fun _ => runUnits (n + 3) tail)
        simp only [bind_assoc] at applyStep
        apply applyStep
        intro e t path
        cases path with
        | ask hit rest =>
          cases hit
          have after := follow_runs rest (fun _ => runUnits (n + 3) tail) (fun _ _ next => ih next)
          simpa only [answer, bind_assoc] using after


/-- Production is mandatory even if a protocol lists only counterfactual
replies. A gap on the actual handler path cannot be hidden by the list. -/
def protocol (answers : Event → List Reply) (globals : List Val) (cells : List Addr) :
    Protocol Reply Unit where
  answers := fun e => .production :: answers e
  resultRoots := fun _ => []
  publicRoots := globals
  publicCells := cells

theorem productionBranch {answers globals cells} {a b : Tree W}
    (h : Related (protocol answers globals cells) a b) :
    ∃ x y, Runs a x ∧ Runs b y ∧
      Related (protocol answers globals cells) (.finish x) (.finish y) := by
  induction h with
  | ok seen => exact ⟨_, _, .ok, .ok, .ok seen⟩
  | raised user seen => exact ⟨_, _, .raised user, .raised user, .raised user seen⟩
  | ask seen live present next ih =>
    obtain ⟨a, b, ha, hb⟩ := present .production (by simp [protocol])
    obtain ⟨x, y, hx, hy, ends⟩ := ih .production (by simp [protocol]) a b ha hb
    exact ⟨x, y, .ask ha hx, .ask hb hy, ends⟩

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
  match hs : exports W p, ht : exports W q with
  | some names, some ns =>
    let .isTrue same := (inferInstance : Decidable (names.Perm ns))
      | throw "changed entry bindings"
    let ⟨pair⟩ ← check compare (protocol answers globals (names.map Prod.snd))
      (max left.length right.length) (path source n left) (path target n right)
    return ⟨source, target, names, hs, ⟨ns, ht, same⟩, pair⟩
  | _, _ => throw "entry did not link"

end CoreJS.InteractivePath.Schedule

end
