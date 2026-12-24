module

public import Checker.Machine.PrivateReset
public import Checker.Machine.Projection

public section

namespace Debundle.Checker.RecordRotation

open CoreJS CoreJS.LinkedBehavior MachineProjection

/-- If the dependent read survives the call, the same declaration can
run on either side. Replaying the write recovers the entire return state,
including host effects outside the destination's region. -/
theorem writeAcross {w : World} {s t : State w} {u : LinkedUnit} {flow : Flow}
    {dest : Addr} {env : Env} {name : Name} {id i n : Nat} {kind : DeclKind} {e : Expr} {v : Val}
    (nz : dest.region ≠ 0) (closed : CoreJS.Access [] (Outside dest.region) s)
    (safe : MachinePrivateReset.safe dest.region u)
    (bound : env.vars.lookup name = some dest)
    (access : MachineProjection.Access (s.cellAt dest) kind)
    (before : Reads {s with region := id+1} env e i v)
    (ran : CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok flow t)
    (after : Reads {t with region := id+1} env e i v) (enough : i+3 ≤ n+2) :
    let decl := CoreJS.inRegion id (Machine.execStmt (n+2) env (.decl kind name e) : M w Flow)
    ∃ mid, decl s = .ok .normal mid ∧
      CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) mid = .ok flow (t.assign dest v) ∧
      decl t = .ok .normal (t.assign dest v) := by
  have kept := MachinePrivateReset.keptRow nz closed safe n ran
  have live : MachineProjection.Access (t.cellAt dest) kind := by
    rw [kept.cells dest rfl]
    exact access
  refine ⟨{s.assign dest v with region := 0}, ?_, ?_, ?_⟩
  · exact (before.declarationBudget bound access.live (n+2)).trans (ite_eq_right (Nat.not_lt.mpr enough))
  · have replay := MachinePrivateReset.replayWrite nz closed safe n v
    dsimp only at replay
    rw [ran, CoreJS.inRegion_result] at replay
    rw [CoreJS.inRegion_result]
    exact replay
  · rw [after.declarationBudget bound live.live, ite_eq_right (Nat.not_lt.mpr enough)]
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ran
    rfl

/-- A completed run of this statement leaves every cell and object of the
region unchanged. Either nothing it can reach leads into the region, or all
it can reach is the shared region and its own. -/
def keeps (s : State World.probe) (u : LinkedUnit) (r : Nat) : Bool :=
  r != 0 && (MachinePrivateReset.safe r u && accessOk s [] (outsideRegion r) ||
    u.id+1 != r && (u.env.capture u.stmt.free).nodes.all (MachinePrivateReset.reachable u) &&
      MachineScope.supported u.stmt && accessOk s [] (MachinePrivateReset.reachable u))

theorem keeps_kept {w : World} {d : Display} {s : State World.probe} {t : State w} {u : LinkedUnit} {r : Nat}
    {flow : Flow} (ok : keeps s u r) (n : Nat)
    (ran : CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) (linkState w d s) = .ok flow t) :
    IsolatedInitializer.Kept r (linkState w d s) t := by
  simp only [keeps, Bool.and_eq_true, Bool.or_eq_true, bne_iff_ne] at ok
  obtain ⟨nz, ⟨safe, closed⟩ | ⟨⟨⟨other, roots⟩, supported⟩, closed⟩⟩ := ok
  · exact MachinePrivateReset.keptRow nz (accessOk_outsideRegion (s := linkState w d s) closed) safe n ran
  · exact MachinePrivateReset.keptPrivate nz other (s := linkState w d s) closed roots supported n ran

/-- Direct intrinsic reads the caller permits, discharged by its promises. -/
structure Intrinsics (ps : List HostPromise) where
  entries : List StableIntrinsic
  holds : ∀ w, HostPromise.Worlds ps w → StableIntrinsic.Worlds entries w

def Intrinsics.none {ps : List HostPromise} : Intrinsics ps := ⟨[], by simp [StableIntrinsic.Worlds]⟩

/-- The actual destination is checked separately from the read. This
certificate describes the swap on returns, not the observation on stops. -/
structure DependentWrite (ps : List HostPromise) (s : State World.probe) (u read : LinkedUnit) where
  dest : Addr
  value : Val
  nz : dest.region ≠ 0
  closed : accessOk s [] (outsideRegion dest.region)
  safe : MachinePrivateReset.safe dest.region u
  ticks : Nat
  step : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    CoreJS.inRegion read.id (Machine.execStmt (n+2) read.env read.stmt) (linkState w d s) =
      .ok .normal {(linkState w d s).assign dest value with region := 0}
  transfer : ∀ w, HostPromise.Worlds ps w → ∀ d n flow t, ticks ≤ n+2 →
    CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) (linkState w d s) = .ok flow t →
    ∃ mid, CoreJS.inRegion read.id (Machine.execStmt (n+2) read.env read.stmt) (linkState w d s) =
        .ok .normal mid ∧
      CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) mid = .ok flow (t.assign dest value) ∧
      CoreJS.inRegion read.id (Machine.execStmt (n+2) read.env read.stmt) t =
        .ok .normal (t.assign dest value)

/-- A declaration can cross a statement when that statement preserves every
cell and object its initializer read. Evaluation uses the shared projection.
The declaration kind only decides how the destination is written: PutValue
needs a live writable var, while a lexical binding is initialized. -/
def dependentWrite? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit)
    (intrinsics : Thunk (Intrinsics ps)) :
    (read : LinkedUnit) → Option (DependentWrite ps s u read)
  | (id, .decl kind name e, env) => do
    let ⟨dest,bound,live⟩ ← destination? s env name kind
    if ok : dest.region ≠ 0 ∧ accessOk s [] (outsideRegion dest.region) ∧
        MachinePrivateReset.safe dest.region u then
      let host := intrinsics.get
      let rhs ← derive? (Fact.within (fun a => keeps s u a.region) (fun key => .objectPrototypeOwnAbsent key ∈ ps))
        host.entries s env e
      let .isTrue cells := (inferInstance : Decidable (∀ a ∈ rhs.cells, keeps s u a.region)) | none
      have before (w : World) (hw : HostPromise.Worlds ps w) (d : Display) :
          Reads {linkState w d s with region := id+1} env e rhs.cost rhs.value :=
        rhs.derivation.replay (host.holds w hw) (fun _ _ => rfl) fun f _ => f.same fun _ => rfl
      have closed (w : World) (d : Display) := accessOk_outsideRegion (s := linkState w d s) ok.2.1
      return ⟨dest,rhs.value,ok.1,ok.2.1,ok.2.2,rhs.cost+3,by
        intro w hw d n enough
        exact ((before w hw d).declarationBudget bound live.live (n+2)).trans
          (ite_eq_right (Nat.not_lt.mpr enough)),by
        intro w hw d n flow t enough ran
        refine writeAcross ok.1 (closed w d) ok.2.2 bound live (before w hw d) ran ?_ enough
        refine rhs.derivation.replay (host.holds w hw)
          (fun a mem => (keeps_kept (cells a mem) n ran).cells a rfl) fun
            | .object a, kept => (keeps_kept kept n ran).objects a rfl
            | .rootAbsent key, promised => fun absent =>
              MachinePrivateReset.keptAbsent ok.1 (closed w d) ok.2.2 n ran
                (key := .str key) (promise := (HostPromise.objectPrototypeOwnAbsent key).id)
                (hw _ promised) absent⟩
    else none
  | _ => none

end Debundle.Checker.RecordRotation

end
