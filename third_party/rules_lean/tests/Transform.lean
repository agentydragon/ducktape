module

public import Seed
public import Step

@[expose] public def Transform.next (n : Nat) : Nat := Step.increment (Seed.double n)
