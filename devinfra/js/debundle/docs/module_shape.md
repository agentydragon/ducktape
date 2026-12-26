# Module shape

The output should read like code that a person wrote. The current files and names of a spec are only a guess about the
original: they may be stale or merely convenient. Judge by the code itself: who calls what, what shares state, and what
stands close together in the bundle.

## Seams

A module needs at least one reason to exist:

- a stable public surface, or several real consumers;
- more references inside than to the outside;
- clear ownership of a layer or subsystem; or
- substantial behavior of its own.

The number of members does not matter. One big service or component is a module. A constant with one consumer is not.

## Fold small modules

Splits tend to produce too many files. Look for files of one to three lines, such as an accessor, predicate, constant or
wrapper, and count lines, not members: a component of 500 lines with one binding is fine.

Fold a small file into

- its only real consumer, not counting files that only re-export; or
- a sibling that was clearly in the same original file. Neighbouring source units and a shared CSS module prefix are the
  strongest signs.

Keep it if many modules use it (a context, a shared constant), if it is a real API boundary, if folding would mix layers,
or if the checker refuses.

Ownership beats closeness. Do not move domain, storage or network logic into a component because only that component calls
it. A reducer belongs with its action constants, and a parser table with its parser.

## Directories

The tree is part of the result. Check each complaint about it against the source. Watch for

- directories with one child, unless they mark a package, route, public API or a family that is still being recovered;
- crowded directories whose files share no rule;
- siblings at different depths, or one concept spread over several roots;
- `foo/foo.js`;
- `utils`, `misc`, `core` and `helpers` without a project rule that gives them meaning.

Write down a convention, its scope and its exceptions when a pattern repeats, so that later work follows it.
