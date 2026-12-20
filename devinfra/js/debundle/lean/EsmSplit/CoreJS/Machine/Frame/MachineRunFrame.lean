module

public import EsmSplit.CoreJS.Machine.Frame.MachineStopFrame
public import EsmSplit.CoreJS.StatementFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- A pause retains local roots in addition to the operand. -/
def ResultSafe (A : HeapNode → Prop) : Ret → Prop
  | .val v => SafeVal A v
  | .vals vs => ∀ v ∈ vs, SafeVal A v
  | .ref ref => ∀ node ∈ ref.nodes, A node
  | .unit | .keys _ => True
  | .flow f => FlowSafe A f
  | .paused v stack => SafeVal A v ∧ SavedRoots A stack

/-- Roots owned by the current instruction, before following the stack. -/
def ControlSafe (A : HeapNode → Prop) : Control → Prop
  | .expr env _ | .args env _ | .target env _ | .stmt env _ | .stmts env _
  | .loop env _ _ _ _ _ => Env.Safe A env
  | .props env a _ | .fields env a _ => Env.Safe A env ∧ A (.obj a)
  | .members env proto c _ => Env.Safe A env ∧ A (.obj proto) ∧ A (.obj c)
  | .chain env _ value receiver _ => Env.Safe A env ∧ SafeVal A value ∧ SafeVal A receiver
  | .bind env _ _ value | .bindProps env _ _ value | .forOfTurn env _ _ _ value =>
    Env.Safe A env ∧ SafeVal A value
  | .bindElems env _ _ cursor _ | .bindRest env _ cursor _ =>
    Env.Safe A env ∧ ∀ it, cursor = some it → it.Safe A
  | .forOfNext env _ _ _ it => Env.Safe A env ∧ it.Safe A
  | .ret out => ResultSafe A out
  | .raise v => SafeVal A v

def ConfigSafe (A : HeapNode → Prop) (c : Config) : Prop :=
  ControlSafe A c.1 ∧ SavedRoots A c.2

/-- A finished machine returns its result or throws a reachable value.
A pause can instead read a binding and keeps all suspended local roots. -/
theorem stop_frame (away : Away r R A) (errors : NativeErrorsFramed W G r R cells A)
    {c : Config} (safe : ConfigSafe A c) {m : M W Ret} (stop : c.stop? = some m) :
    ReachFrame G r R cells A (ResultSafe A) m := by
  unfold Config.stop? at stop
  split at stop
  · rename_i out done
    cases stop
    unfold Config.finished? at done
    split at done
    · cases done
      exact reachFrame_pure r R cells A _ safe.1
    · cases done
      exact reachFrame_errorValue _ safe.1
    · contradiction
  · split at stop
    · rename_i read stack pause
      cases stop
      unfold Config.pause? at pause
      split at pause
      · rename_i value rest _
        cases pause
        have hv : SafeVal A value := safe.1 value List.mem_cons_self
        have roots : SavedRoots A stack := fun node hn => safe.2 node (List.mem_append_right _ hn)
        exact reachFrame_pure r R cells A (P := ResultSafe A) (Ret.paused value stack) ⟨hv, roots⟩
      · rename_i env target x rest _
        cases pause
        simp only [map_eq_pure_bind]
        apply (reachFrame_readVar away errors env x safe.1).bind
        intro v hv
        exact reachFrame_pure r R cells A (P := ResultSafe A) (Ret.paused v (savedTarget env target rest))
          ⟨hv, savedTarget_roots env safe.1 target rest safe.2⟩
      · contradiction
    · contradiction

/-- The step premise is needed only when neither a terminal return or
throw nor an await pause has already determined this run. -/
theorem run_frame (away : Away r R A) (errors : NativeErrorsFramed W G r R cells A)
    (fuel : Nat)
    (steps : ∀ k < fuel, ∀ c : Config, ConfigSafe A c → c.stop? (W := W) = none →
      ReachFrame G r R cells A (ConfigSafe A) (step (hooks W k) c))
    (c : Config) (safe : ConfigSafe A c) :
    ReachFrame G r R cells A (ResultSafe A) (run (W := W) fuel c) := by
  induction fuel generalizing c with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) (fun _ _ _ _ => trivial) fun _ _ _ => trivial
  | succ n ih =>
    rw [run]
    cases stopped : c.stop? (W := W) with
    | some m => exact stop_frame away errors safe stopped
    | none =>
      apply (steps n (by omega) c safe stopped).bind
      intro next ok
      exact ih (fun k hk => steps k (by omega)) next ok

end CoreJS.Machine

end
