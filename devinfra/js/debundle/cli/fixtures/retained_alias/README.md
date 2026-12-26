The source declares a setter beside the mutable binding. The writer can
move to another module and call that setter; the entry re-exports the
binding as `current`. Moving the assignment itself would write through
an immutable ESM import. Debundle rejects that move when an assigned
name is imported (../../../checker/Graph/Transition.lean), and checks written imports
again at readback. No setter is synthesized by the split.

The strict CLI certifies normal startup with the local host. The Node
test also probes propagation and a later delivery using fresh instances
of the emitted modules. Those probes are outside the startup certificate.
