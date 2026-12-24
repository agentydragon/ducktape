module

public import Checker.Machine.Initializer
public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.Footprint.PropertyReadFootprint
public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Machine.MachineStableIntrinsic
public import EsmSplit.CoreJS.OwnDataRead
public import EsmSplit.CoreJS.PrimitiveLiteral
import EsmSplit.CoreJS.Host.HostAdmission
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace Debundle.Checker.MachineProjection

open CoreJS CoreJS.Machine

variable {w : World} {s : State w} {env : Env} {a b : Expr} {x y v : Val} {i j : Nat}

/-- A projection is relative to the reached store. It consumes exactly the
expression's own transitions, preserving the state and the saved frames. -/
@[expose] def Reads (s : State w) (env : Env) (a : Expr) (cost : Nat) (v : Val) : Prop :=
  Evaluates s env a cost v s

theorem Reads.literal (hit : a.literalValue? = some v) : Reads s env a 1 v := by
  exact fun k n => congrFun (Machine.literalStep hit env k n) s

/-- ToString on a String is identity. Entering the operand and resuming its
frame still consume two transitions. -/
theorem Reads.toString {text : JSString} (arg : Reads s env a i (.str text)) :
    Reads s env (.unary .toString a) (i + 2) (.str text) := by
  intro k n
  rw [show n + (i + 2) = n + 1 + i + 1 by omega]
  change Machine.run (n + 1 + i) (.expr env a, .unaryOperand .toString :: k) s = _
  rw [arg] <;> rfl

theorem Reads.named {name : Name} (live : readVar env name s = .ok v s) : Reads s env (.var name) 1 v :=
  Evaluates.named live

/-- GetValue (#sec-getvalue) for a literal String key. In particular the
receiver is evaluated before Get (#sec-get-o-p); a getter cannot be
discarded on the strength of the receiver's spelling. -/
theorem Reads.member {key : String} (base : Reads s env a i x)
    (get : ∀ n, getProp (Machine.call n) x (.str key) s = .ok v s) :
    Reads s env (.get a (.str key)) (i + 4) v :=
  Evaluates.member base get

/-- The key is evaluated before the receiver, then the
[in operator](https://tc39.es/ecma262/#sec-relational-operators-runtime-semantics-evaluation)
calls HasProperty. -/
theorem Reads.presence {key : String} (base : Reads s env a i x)
    (test : hasProp (.str key) x s = .ok v s) :
    Reads s env (.hasProp (.str (.text key)) a) (i + 4) v := by
  intro k n
  rw [show n + (i + 4) = n + 1 + i + 1 + 1 + 1 by omega]
  change Machine.run (n + 1 + i) (.expr env a, .hasBase (.str key) :: k) s = _
  rw [base]
  exact resumeValue test k n

/-- The direct branch of [ApplyStringOrNumericBinaryOperator](https://tc39.es/ecma262/#sec-applystringornumericbinaryoperator)
and comparisons. Prove success for any call implementation. An object
can be compared by identity, but addition can invoke ToPrimitive. -/
def directBinary? (w : World) (op : BinOp) (x y : Val) :
    Option {v : Val // ∀ call : Call w, applyBinary call op x y = pure v} :=
  if direct : objectAddition op x y = false then
    match hit : binop op x y w.hostObject with
    | .ok value => some ⟨value, by
        intro call
        simp only [applyBinary, direct, Bool.false_eq_true, ↓reduceIte, hit]
        rfl⟩
    | .error _ => none
  else none

/-- Evaluate the left operand before the right. Entering the expression
and returning through the two operand frames cost three transitions. -/
theorem Reads.binary {op : BinOp} (left : Reads s env a i x) (right : Reads s env b j y)
    (operation : ∀ n, applyBinary (Machine.call n) op x y s = .ok v s) :
    Reads s env (.binary op a b) (i + j + 3) v :=
  Evaluates.binary left right operation

theorem Reads.declaration (h : Reads s env a i v) (kind : DeclKind) (name : Name) (n : Nat) :
    Machine.execStmt (n + 3 + i + 1) env (.decl kind name a) s =
      ((if kind == .var then writeVar env name v else initVar env name v) >>= fun _ => pure .normal) s := by
  change (Machine.run (n + 3 + i) (.expr env a, [.declStmt env kind name]) >>= Ret.flow?) s = _
  rw [M.bind_apply, h, ← M.bind_apply]
  exact congrFun (SharedPrefix.finish env kind name v n) s

private theorem varBoundary {w : World} {s : State w} {env : Env} {x : Name} {e : Expr}
    {dest : Addr} {old v : Val} {cost : Nat} (bound : env.vars.lookup x = some dest)
    (live : s.cellAt dest = some ⟨some old, true⟩) (read : Reads s env e cost v) (n : Nat) :
    Machine.execStmt (n+1+cost+1) env (.decl .var x e) s =
      if n = 0 then .fuel else .ok .normal (s.assign dest v) := by
  have write : writeVar env x v s = .ok () (s.assign dest v) := by
    simp only [writeVar, bound, M.bind_apply, getState, live]
    rfl
  change (Machine.run (n+1+cost) (.expr env e, [.declStmt env .var x]) >>= Ret.flow?) s = _
  rw [M.bind_apply, read, ← M.bind_apply]
  change ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>=
    Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  cases n <;> rfl

private theorem declBoundary {env : Env} {s : State w} {x : Name} {e : Expr} {k : DeclKind}
    {id dest v} {cost : Nat} (bound : env.vars.lookup x = some dest)
    (live : k = .var → ∃ old, s.cellAt dest = some ⟨some old, true⟩)
    (read : Reads {s with region := id+1} env e cost v) (n : Nat) :
    CoreJS.inRegion id (Machine.execStmt (n+1+cost+1) env (.decl k x e)) s =
      if n = 0 then .fuel else .ok .normal {s.assign dest v with region := 0} := by
  by_cases lex : k = .var
  · subst k
    obtain ⟨old, cell⟩ := live rfl
    have step := varBoundary (old := old) bound (by exact cell) read n
    simp only [CoreJS.inRegion, modifyState, M.bind_apply, step]
    cases n <;> rfl
  · have step : Machine.execStmt (n+1+cost+1) env (.decl k x e) {s with region := id+1} =
        (Machine.run (n+1) (.ret (.val v), [.declStmt env k x]) >>= Ret.flow?) {s with region := id+1} := by
      change (Machine.run (n+1+cost) (.expr env e, [.declStmt env k x]) >>= Ret.flow?) _ = _
      rw [M.bind_apply, read, ← M.bind_apply]
    have finish : (Machine.run (n+1) (.ret (.val v), [.declStmt env k x]) : M w Ret) =
        ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>= Machine.run n) := by
      cases k <;> first | contradiction | rfl
    simp only [CoreJS.inRegion, modifyState, M.bind_apply, step, finish, initVar, bound]
    cases n <;> rfl

/-- Enter, evaluate, write and stop. The last two steps distinguish a
successful declaration from a read that exhausts the remaining fuel. -/
theorem Reads.declarationBudget {id dest} {kind : DeclKind} {name : Name}
    (read : Reads {s with region := id+1} env a i v)
    (bound : env.vars.lookup name = some dest)
    (live : kind = .var → ∃ old, s.cellAt dest = some ⟨some old, true⟩) (fuel : Nat) :
    CoreJS.inRegion id (Machine.execStmt fuel env (.decl kind name a)) s =
      if fuel < i + 3 then .fuel else .ok .normal {s.assign dest v with region := 0} := by
  apply Suspending.resultAtBoundary (k := i+2)
    (fun le => Suspending.unitStep_le le id env (.decl kind name a) s)
  · simpa [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using declBoundary bound live read 0
  · simpa [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using declBoundary bound live read 1

/-- Lexical initialization needs a linked cell. Assignment to a hoisted
var reads that cell, so it must already contain a writable binding. -/
inductive Access (cell : Option Binding) : DeclKind → Prop where
  | var {old} (live : cell = some ⟨some old, true⟩) : Access cell .var
  | lexical {kind} (lex : kind ≠ .var) (present : cell.isSome) : Access cell kind

theorem Access.live {cell kind} (access : Access cell kind) :
    kind = .var → ∃ old, cell = some ⟨some old, true⟩ := by
  rintro rfl
  cases access with
  | var live => exact ⟨_, live⟩
  | lexical lex _ => exact (lex rfl).elim

def destination? (s : State w) (env : Env) (x : Name) (kind : DeclKind) :
    Option {dest : Addr // env.vars.lookup x = some dest ∧ Access (s.cellAt dest) kind} := do
  let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
  if var : kind = .var then
    match live : s.cellAt dest with
    | some ⟨some _, true⟩ => return ⟨dest, bound, var ▸ .var live⟩
    | _ => none
  else
    let .isTrue present := (inferInstance : Decidable ((s.cellAt dest).isSome = true)) | none
    return ⟨dest, bound, .lexical var present⟩

/-- Only selected promises already discharged for this world are usable. -/
structure Contract (w : World) where
  constructorRead : ∀ binding identity : String,
    Option (PLift (w.StableRead (.binding binding) (.identity identity)))
  entries : List StableIntrinsic
  holds : StableIntrinsic.Worlds entries w

def Contract.empty : Contract w := ⟨fun _ _ => none, [], by simp [StableIntrinsic.Worlds]⟩

def Contract.admitted {ps : List HostPromise} (hw : HostPromise.Worlds ps w) : Contract w :=
  let constructorRead (binding identity : String) :=
    (HostPromise.observedBinding? ps binding identity).map fun read => PLift.up (read.down w hw)
  ⟨constructorRead, HostPromise.intrinsics ps, HostPromise.intrinsics_worlds hw⟩

/-- Specializing the filtered contract to the original admitted world
cannot restore a constructor whose binding the source overwrites. -/
theorem Contract.after_write {ps : List HostPromise} (hw : HostPromise.Worlds ps w)
    {written : List HostRef} {binding : String} (hit : HostRef.binding binding ∈ written)
    (identity : String) :
    (Contract.admitted ((HostPromise.withoutReads written ps).2 w hw)).constructorRead
      binding identity = none := by
  simp only [Contract.admitted, HostPromise.observedBinding_after_write ps binding identity hit,
    Option.map_none]

/-- Revalidate at each current prefix. Adjacent cell-only effects preserve
the heap, but must also leave every read binding unchanged. -/
structure Projection (s : State w) (env : Env) (e : Expr) where
  cells : List Addr
  value : Val
  cost : Nat
  replay : ∀ t : State w, CellsAgree (· ∈ cells) t s → t.heap = s.heap → Reads t env e cost value

/-- Four additional transitions per static member: enter the base,
resume it, evaluate the key and perform the read. The root costs one. -/
@[expose] def pathExtra : Expr → Nat
  | .get base _ => pathExtra base + 4
  | _ => 0

/-- A path depends on its root cell and each ordinary receiver traversed.
The caller chooses which heap addresses are stable across the peer. -/
structure Path (stable : Addr → Prop) (s : State w) (env : Env) (e : Expr) where
  root : Addr
  value : Val
  receiver : ∀ {a b}, e = .get a b → ∃ addr, stable addr
  replay : ∀ {v : World} (t : State v), t.cellAt root = s.cellAt root →
    (∀ a, stable a → t.objAt a = s.objAt a) → Reads t env e (pathExtra e + 1) value

/-- GetValue (#sec-getvalue) at a live binding, followed by OrdinaryGet
(#sec-ordinaryget) restricted to own data properties. A proxy, accessor,
inherited property or unstable intermediate receiver rejects the path. So does
a realm object, which the page can change before the program starts. -/
def path? (stable : Addr → Prop) [DecidablePred stable] (s : State w) (env : Env) :
    (e : Expr) → Option (Path stable s env e)
  | .var name => do
    match linked : env.vars.lookup name with
    | none => none
    | some src =>
      match live : s.cellAt src with
      | some ⟨some v, _⟩ =>
        return ⟨src, v, (by intro a b h; cases h), fun t same _ => Reads.named (by
          simp only [readVar, linked, M.bind_apply, getState, same.trans live]
          rfl)⟩
      | _ => none
  | .get base (.str (.text key)) => do
    let parent ← path? stable s env base
    match address : parent.value with
    | .obj addr =>
      if safe : stable addr ∧ addr.region ≠ 0 then
        match found : s.objAt addr with
        | some obj =>
          match plain : obj.proxy, field : obj.props.lookup (.str key) with
          | none, some (.data value _ _ _) =>
            return ⟨parent.root, value, fun _ => ⟨addr, safe.1⟩, by
              intro _ t same heap
              have read := parent.replay t same heap
              rw [address] at read
              exact Reads.member read fun _ => getProp_ownData _ ((heap addr safe.1).trans found) plain field⟩
          | _, _ => none
        | none => none
      else none
    | _ => none
  | _ => none

/-- Heap facts a read can depend on. An object row is compared as a whole.
A failed lookup also passes through Object.prototype, which other code may
change as long as it does not define the key there. -/
inductive Fact where
  | object (a : Addr)
  | rootAbsent (key : String)

@[expose] def Fact.Kept (ready : State u) (s : State w) : Fact → Prop
  | .object a => s.objAt a = ready.objAt a
  | .rootAbsent key => ready.RootOwnAbsent (.str key) → s.RootOwnAbsent (.str key)

theorem Fact.same {ready : State u} {s : State w} (f : Fact) (rows : ∀ a, s.objAt a = ready.objAt a) :
    f.Kept ready s := by
  cases f with
  | object a => exact rows a
  | rootAbsent key =>
    intro absent
    unfold State.RootOwnAbsent at absent ⊢
    rwa [rows]

/-- Permit object rows and absent prototype keys separately. -/
@[expose] def Fact.within (objects : Addr → Prop) (absent : String → Prop) : Fact → Prop
  | .object a => objects a
  | .rootAbsent key => absent key

instance {objects : Addr → Prop} {absent : String → Prop} [DecidablePred objects] [DecidablePred absent] :
    DecidablePred (Fact.within objects absent)
  | .object a => inferInstanceAs (Decidable (objects a))
  | .rootAbsent key => inferInstanceAs (Decidable (absent key))

/-- The lookup on an ordinary receiver either stops at its own descriptor
or misses both the receiver and Object.prototype. Other chains are refused. -/
inductive Presence (stable : Fact → Prop) (s : State w) (a : Addr) (key : String) : Bool → Prop where
  | own {o p} (found : s.objAt a = some o) (ordinary : o.proxy = none)
      (slot : o.props.lookup (.str key) = some p) (known : p ≠ .unobserved) : Presence stable s a key true
  | absent (keep : stable (.rootAbsent key)) (miss : AbsentProperty s a objectProto key) :
      Presence stable s a key false

private def presence? (stable : Fact → Prop) [DecidablePred stable] (s : State w) (a : Addr) (key : String) :
    Option ((b : Bool) × PLift (Presence stable s a key b)) := do
  -- The page can change a realm object before the program starts.
  guard (a.region ≠ 0)
  let ⟨o, found⟩ ← (s.objAt a).attach
  let .isTrue ordinary := (inferInstance : Decidable (o.proxy = none)) | none
  match slot : o.props.lookup (.str key) with
  | some .unobserved => none
  | some (.data ..) | some (.accessor ..) | some (.named ..) =>
    return ⟨true, ⟨.own found ordinary slot (by simp)⟩⟩
  | none =>
    let ⟨p, parent⟩ ← (s.objAt objectProto).attach
    let .isTrue keep := (inferInstance : Decidable (stable (.rootAbsent key))) | none
    let .isTrue receiver := (inferInstance : Decidable (o.proto = some objectProto ∧ o.integerView = none)) | none
    let .isTrue root := (inferInstance : Decidable (p.proto = none ∧ p.integerView = none ∧
      p.proxy = none ∧ p.props.lookup (.str key) = none)) | none
    return ⟨false, ⟨.absent keep ⟨⟨o, found, receiver.1, receiver.2, ordinary, slot⟩, ⟨p, parent, root⟩⟩⟩⟩

private theorem Presence.absentAt {stable : Fact → Prop} {ready : State u} {s : State w} {addr : Addr} {key : String}
    (h : Presence stable ready addr key false) (safe : stable (.object addr))
    (kept : ∀ f, stable f → f.Kept ready s) : AbsentProperty s addr objectProto key := by
  cases h with
  | absent keep miss =>
    obtain ⟨o, found, rest⟩ := miss.receiverRecord
    exact ⟨⟨o, (kept _ safe).trans found, rest⟩, kept _ keep miss.parentRecord⟩

private theorem Presence.test {stable : Fact → Prop} {ready : State u} {s : State w} {addr : Addr} {key : String}
    {b : Bool} (h : Presence stable ready addr key b) (safe : stable (.object addr))
    (kept : ∀ f, stable f → f.Kept ready s) : hasProp (.str key) (.obj addr) s = .ok (.bool b) s := by
  cases b with
  | false => exact ((h.absentAt safe kept).observe (by decide) (Machine.call 0)).2
  | true =>
    cases h with
    | own found ordinary slot known => exact hasProp_own ((kept _ safe).trans found) ordinary slot known

private def binary? (op : BinOp) (left : Projection s env a) (right : Projection s env b) :
    Option (Projection s env (.binary op a b)) := do
  let ⟨value, ok⟩ ← directBinary? w op left.value right.value
  return ⟨left.cells ++ right.cells, value, left.cost + right.cost + 3, by
    intro t agree heap
    exact Reads.binary (left.replay t (agree.mono fun _ h => List.mem_append_left _ h) heap)
      (right.replay t (agree.mono fun _ h => List.mem_append_right _ h) heap)
      fun n => congrFun (ok (Machine.call n)) t⟩

theorem Reads.conditional {yes no : Expr} {chosen : Bool} (test : Reads s env a i x)
    (truth : toBoolean x w.hostObject = .ok chosen)
    (branch : Reads s env (if chosen then yes else no) j v) :
    Reads s env (.cond a yes no) (i + j + 2) v := by
  intro k n
  rw [show n + (i + j + 2) = n + j + 1 + i + 1 by omega]
  change Machine.run (n + j + 1 + i) (.expr env a, .condTest env yes no :: k) s = _
  rw [test]
  change ((Next.over k <$> guarded (do
    if ← lift (toBoolean x w.hostObject) then pure (.expr env yes, []) else pure (.expr env no, []))) >>=
    Machine.run (n + j)) s = _
  rw [truth]
  cases chosen <;> exact branch k n

private def conditional {yes no : Expr} (test : Projection s env a) {chosen : Bool}
    (truth : toBoolean test.value w.hostObject = .ok chosen)
    (branch : Projection s env (if chosen then yes else no)) : Projection s env (.cond a yes no) :=
  ⟨test.cells ++ branch.cells, branch.value, test.cost + branch.cost + 2, fun t agree heap =>
    Reads.conditional (test.replay t (agree.mono fun _ h => List.mem_append_left _ h) heap) truth
      (branch.replay t (agree.mono fun _ h => List.mem_append_right _ h) heap)⟩

/-- The expression traversal is shared by concrete-world projections and
closed reads valid in every admitted world. Only the selected arm is visited. -/
private structure Algebra (P : Expr → Type) where
  leaf : (e : Expr) → Option (P e)
  unary : ∀ {a}, (op : UnOp) → P a → Option (P (.unary op a))
  binary : ∀ {a b}, (op : BinOp) → P a → P b → Option (P (.binary op a b))
  select : ∀ {test}, P test → (yes no : Expr) →
    Option ((chosen : Bool) × (P (if chosen then yes else no) → P (.cond test yes no)))

private def fold {P : Expr → Type} (alg : Algebra P) : (e : Expr) → Option (P e)
  | .unary op arg => do alg.unary op (← fold alg arg)
  | .binary op left right => do alg.binary op (← fold alg left) (← fold alg right)
  | .cond test yes no => do
    match ← alg.select (← fold alg test) yes no with
    | ⟨true, finish⟩ => return finish (← fold alg yes)
    | ⟨false, finish⟩ => return finish (← fold alg no)
  | e => alg.leaf e

/-- Pure unary results. The frame consumes two transitions and preserves
the operand's footprint. Clients transporting that footprint do not need
to classify individual operators. -/
inductive Unary : UnOp → Val → Val → Prop where
  | pos (n : Float) : Unary .pos (.num n) (.num n)
  | neg (n : Float) : Unary .neg (.num n) (.num (-n))
  | not (b : Bool) : Unary .not (.bool b) (.bool (!b))
  | text (t : JSString) : Unary .toString (.str t) (.str t)

/-- Retain the original operands and all-world operator equations for the
audit; machine costs do not describe the evaluator's fuel. -/
inductive Evidence (stable : Fact → Prop) (entries : List StableIntrinsic) (ready : State u) (env : Env) :
    Expr → Val → List Addr → Nat → Prop where
  | literal {e v} (hit : Expr.literalValue? e = some v) : Evidence stable entries ready env e v [] 1
  | named {name src v mutable} (linked : env.vars.lookup name = some src)
      (live : ready.cellAt src = some ⟨some v, mutable⟩) :
      Evidence stable entries ready env (.var name) v [src] 1
  | member {base key} (path : Path (fun a => stable (.object a)) ready env (.get base key)) :
      Evidence stable entries ready env (.get base key) path.value [path.root] (pathExtra (.get base key) + 1)
  | missing {base key a} (path : Path (fun a => stable (.object a)) ready env base) (receiver : path.value = .obj a)
      (safe : stable (.object a)) (lookup : Presence stable ready a key false) :
      Evidence stable entries ready env (.get base (.str (.text key))) .undef [path.root] (pathExtra base + 5)
  | presence {base key a b} (path : Path (fun a => stable (.object a)) ready env base) (receiver : path.value = .obj a)
      (safe : stable (.object a)) (lookup : Presence stable ready a key b) :
      Evidence stable entries ready env (.hasProp (.str (.text key)) base) (.bool b) [path.root] (pathExtra base + 5)
  | direct {d : StableIntrinsic} (mem : d ∈ entries) (read : d.DirectRead) :
      Evidence stable entries ready env d.readExpr d.property.value.val [] 7
  | unary {a x op v cells i} (operand : Evidence stable entries ready env a x cells i) (ok : Unary op x v) :
      Evidence stable entries ready env (.unary op a) v cells (i+2)
  | binary {a b x y op v l r i j} (left : Evidence stable entries ready env a x l i)
      (right : Evidence stable entries ready env b y r j)
      (ok : ∀ w, StableIntrinsic.Worlds entries w → ∀ call : Call w, applyBinary call op x y = pure v) :
      Evidence stable entries ready env (.binary op a b) v (l ++ r) (i+j+3)
  | conditional {test yes no : Expr} {x : Val} {chosen : Bool} {v l r i j}
      (condition : Evidence stable entries ready env test x l i)
      (truth : ∀ w, StableIntrinsic.Worlds entries w → toBoolean x w.hostObject = .ok chosen)
      (branch : Evidence stable entries ready env (if chosen then yes else no) v r j) :
      Evidence stable entries ready env (.cond test yes no) v (l ++ r) (i+j+2)

/-- A cell-only client cannot assume anything about heap objects. -/
abbrev Derivation {u : World} := Evidence (u := u) (fun _ => False)

/-- A reached binding must retain its full record, including initialization. -/
abbrev Preserves (ready : State u) (cells : List Addr) (t : State w) :=
  ∀ a ∈ cells, t.cellAt a = ready.cellAt a

theorem Evidence.replay {stable entries e cells cost} {ready : State u}
    (h : Evidence stable entries ready env e v cells cost)
    (hw : StableIntrinsic.Worlds entries w) (same : Preserves ready cells s)
    (heap : ∀ f, stable f → f.Kept ready s) :
    Reads s env e cost v := by
  induction h with
  | literal hit => exact Reads.literal hit
  | @named name src _ _ linked live =>
    exact Reads.named (by
      simp only [readVar, linked, M.bind_apply, getState, (same src (by simp)).trans live]
      rfl)
  | member p => exact p.replay s (same p.root (by simp)) fun _ => heap (.object _)
  | missing p receiver safe lookup =>
    exact Reads.member (receiver ▸ p.replay s (same p.root (by simp)) fun _ => heap (.object _))
      fun n => ((lookup.absentAt safe heap).observe (by decide) (Machine.call n)).1
  | presence p receiver safe lookup =>
    exact Reads.presence (receiver ▸ p.replay s (same p.root (by simp)) fun _ => heap (.object _))
      (lookup.test safe heap)
  | direct mem direct => exact Evaluates.intrinsic (hw _ mem) direct
  | @unary a x op v cells i _ ok ih =>
    intro k n
    rw [show ∀ i, n + (i + 2) = n + 1 + i + 1 from fun i => by omega]
    have step := ih same (.unaryOperand op :: k) (n+1)
    cases ok <;> exact step
  | binary _ _ ok left right =>
    exact Reads.binary (left fun a ha => same a (List.mem_append_left _ ha))
      (right fun a ha => same a (List.mem_append_right _ ha))
      fun n => congrFun (ok w hw (Machine.call n)) s
  | conditional _ truth _ test branch =>
    exact Reads.conditional (test fun a ha => same a (List.mem_append_left _ ha)) (truth w hw)
      (branch fun a ha => same a (List.mem_append_right _ ha))

theorem Evidence.read {entries e cells cost} {ready : State u} (h : Derivation entries ready env e v cells cost)
    (hw : StableIntrinsic.Worlds entries w) (same : Preserves ready cells s) :
    Reads s env e cost v := h.replay hw same (fun _ bad => bad.elim)

structure Operand (stable : Fact → Prop) (entries : List StableIntrinsic) (ready : State u) (env : Env) (e : Expr) where
  value : Val
  cost : Nat
  usesHost : Bool
  cells : List Addr
  derivation : Evidence stable entries ready env e value cells cost

abbrev Intrinsic {u : World} := Operand (u := u) (fun _ => False)

/-- An alternative lookup must return the first linked binding for
every name, including the absence of a binding. -/
abbrev Lookup (env : Env) := {f : Name → Option Addr // ∀ x, f x = env.vars.lookup x}

def direct (env : Env) : Lookup env := ⟨fun x => env.vars.lookup x,fun _ => rfl⟩

/-- Resolve the receiver along own data properties, then the key on it. -/
private def lookup? (stable : Fact → Prop) [DecidablePred stable] (ready : State u) (env : Env)
    (base : Expr) (key : String) :
    Option ((path : Path (fun a => stable (.object a)) ready env base) ×' (a : Addr) ×' (_ : path.value = .obj a) ×'
      (_ : stable (.object a)) ×' (b : Bool) ×' PLift (Presence stable ready a key b)) := do
  let path ← path? (fun a => stable (.object a)) ready env base
  match receiver : path.value with
  | .obj a =>
    let .isTrue safe := (inferInstance : Decidable (stable (.object a))) | none
    let ⟨b, lookup⟩ ← presence? stable ready a key
    return ⟨path, a, receiver, safe, b, lookup⟩
  | _ => none

private def reachedLeaf (stable : Fact → Prop) [DecidablePred stable] (entries : List StableIntrinsic) (ready : State u) (env : Env)
    (lookup : Lookup env) :
    (e : Expr) → Option (Operand stable entries ready env e)
  | .var name => do
    let ⟨src, hit⟩ ← (lookup.val name).attach
    have linked := (lookup.property name).symm.trans hit
    match live : ready.cellAt src with
    | some ⟨some v, _⟩ => return ⟨v, 1, false, [src], .named linked live⟩
    | _ => none
  | e => do
    if let some ⟨v, lit⟩ := e.literalValue?.attach then return ⟨v, 1, false, [], .literal lit⟩
    if let some ⟨d, mem, same, direct⟩ := StableIntrinsic.selectDirect? entries e then
      return ⟨d.property.value.val, 7, true, [], by rw [same]; exact .direct mem direct⟩
    match eq : e with
    | .get base key =>
      if let some path := path? (fun a => stable (.object a)) ready env (.get base key) then
        return eq.symm ▸ (⟨_, _, false, _, .member path⟩ : Operand stable entries ready env (.get base key))
      match field : key with
      | .str (.text name) =>
        let ⟨path, _, receiver, safe, false, ⟨lookup⟩⟩ ← lookup? stable ready env base name | none
        return eq.symm ▸ field.symm ▸ (⟨_, _, false, _, .missing path receiver safe lookup⟩ :
          Operand stable entries ready env (.get base (.str (.text name))))
      | _ => none
    | .hasProp (.str (.text name)) base =>
      let ⟨path, _, receiver, safe, _, ⟨lookup⟩⟩ ← lookup? stable ready env base name
      return eq.symm ▸ (⟨_, _, false, _, .presence path receiver safe lookup⟩ :
        Operand stable entries ready env (.hasProp (.str (.text name)) base))
    | _ => none

private theorem uniformTruth {v : Val} {chosen : Bool} (hit : toBoolean v = .ok chosen) (w : World) :
    toBoolean v w.hostObject = .ok chosen := by
  cases v <;> first | exact hit | cases hit

private def reachedBinary {stable : Fact → Prop} {entries : List StableIntrinsic} {ready : State u} (op : BinOp)
    (left : Operand stable entries ready env a) (right : Operand stable entries ready env b) :
    Option (Operand stable entries ready env (.binary op a b)) := do
  let .isTrue arith := decEq op.comparison false | none
  let .isTrue direct := decEq (objectAddition op left.value right.value) false | none
  match hit : binop op left.value right.value with
  | .ok result =>
    have ok (w : World) (call : Call w) :
        applyBinary call op left.value right.value = pure result := by
      simp only [applyBinary, direct, Bool.false_eq_true, ↓reduceIte, binop_arithmetic arith, hit]
      rfl
    return ⟨result, left.cost + right.cost + 3,
      left.usesHost || right.usesHost, left.cells ++ right.cells,
      .binary left.derivation right.derivation (fun w _ => ok w)⟩
  | .error _ => none

/-- Record host use only for leaves visited by the fold. A closed literal
can be the independent peer of a descriptor-dependent expression. -/
private def deriveFrom? (stable : Fact → Prop) [DecidablePred stable] (entries : List StableIntrinsic) (ready : State u)
    (env : Env) (e : Expr) (lookup : Lookup env := direct env) :
    Option (Operand stable entries ready env e) :=
  fold (P := Operand stable entries ready env) {
    leaf := reachedLeaf stable entries ready env lookup
    unary := fun op p => do
      match which : op, hit : p.value with
      | .pos, .num n => return ⟨.num n, p.cost+2, p.usesHost, p.cells, by rw [which]; exact .unary (hit ▸ p.derivation) (.pos n)⟩
      | .neg, .num n => return ⟨.num (-n), p.cost+2, p.usesHost, p.cells, by rw [which]; exact .unary (hit ▸ p.derivation) (.neg n)⟩
      | .not, .bool b =>
        return ⟨.bool (!b), p.cost+2, p.usesHost, p.cells, by rw [which]; exact .unary (hit ▸ p.derivation) (.not b)⟩
      | .toString, .str t =>
        return ⟨.str t, p.cost+2, p.usesHost, p.cells, by rw [which]; exact .unary (hit ▸ p.derivation) (.text t)⟩
      | _, _ => none
    binary := reachedBinary
    select := fun test _yes _no => do
      match hit : toBoolean test.value with
      | .ok chosen =>
        return ⟨chosen, fun branch => ⟨branch.value, test.cost + branch.cost + 2,
          test.usesHost || branch.usesHost, test.cells ++ branch.cells,
          .conditional test.derivation (fun w _ => uniformTruth hit w) branch.derivation⟩⟩
      | .error _ => none
  } e

/-- Read the given objects of the program. A key that the receiver lacks needs
its promise: the page can put a getter for it on `Object.prototype`. -/
def derive? (objects : Addr → Prop) [DecidablePred objects] (ps : List HostPromise) (entries : List StableIntrinsic)
    (ready : State u) (env : Env) (e : Expr) (lookup : Lookup env := direct env) :
    Option (Operand (Fact.within objects fun key => .objectPrototypeOwnAbsent key ∈ ps) entries ready env e) :=
  deriveFrom? _ entries ready env e lookup

def intrinsic? {u : World} := deriveFrom? (u := u) (fun _ => False)

private def projectLeaf (contract : Contract w) (s : State w) (env : Env) (e : Expr) :
    Option (Projection s env e) := do
  if let .callMethod .. := e then
    let ⟨d, mem, shape⟩ ← StableIntrinsic.selectValue? contract.entries e
    let result := shape.result
    return ⟨[], result.value, result.cost, fun t _ _ => result.read (contract.holds d mem) t env⟩
  let result ← reachedLeaf (fun _ => True) contract.entries s env (direct env) e
  return ⟨result.cells, result.value, result.cost, fun _ same heap =>
    result.derivation.replay contract.holds same (fun f _ => f.same fun _ => by simp only [State.objAt, heap])⟩

def project (contract : Contract w) (s : State w) (env : Env) : (e : Expr) → Option (Projection s env e) :=
  fold (P := Projection s env) {
    leaf := projectLeaf contract s env
    unary := fun op p => do
      match which : op, h : p.value with
      | .toString, .str text => return ⟨p.cells, .str text, p.cost + 2, fun t agree heap =>
          by rw [which]; exact Reads.toString (h ▸ p.replay t agree heap)⟩
      | _, _ => none
    binary := binary?
    select := fun test _yes _no => do
      match hit : toBoolean test.value w.hostObject with
      | .ok chosen => return ⟨chosen, fun branch => conditional test hit branch⟩
      | .error _ => none
  }

end Debundle.Checker.MachineProjection

end
