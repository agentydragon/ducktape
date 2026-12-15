//! Import priority for owners that only proposal fragments create.
//!
//! The authored `import_order` keeps its relative order: a wrong authored
//! order stays a `later` spec gap rather than being silently repaired. Each
//! added owner goes after every owner it reads from and before every owner
//! that reads from it, as late as those constraints allow, ties in argument
//! order. Owners need not be contiguous; only who reads whom matters.

use selector_ownership::UnitReferences;
use serde::Serialize;
use spec::ModulePath;
use std::collections::{BTreeMap, BTreeSet};

use super::spec_gaps::first_declaring;

/// An owner cycle that no order satisfies: each owner reads a binding the
/// next declares, or follows it in the authored order. The order places the
/// cycle's earliest-due added owner first, so the broken edge is a `later`
/// spec gap.
#[derive(Debug, PartialEq, Serialize)]
pub struct OrderCycle {
    pub owners: Vec<ModulePath>,
}

pub struct Priority {
    pub order: Vec<ModulePath>,
    pub cycles: Vec<OrderCycle>,
}

/// `unit_owners` and `references` are indexed by source-unit ordinal.
pub fn place_added_owners(
    authored: &[ModulePath],
    added: &[ModulePath],
    unit_owners: &[Option<&ModulePath>],
    references: &[UnitReferences],
) -> Priority {
    let nodes: Vec<&ModulePath> = authored.iter().chain(added).collect();
    let index: BTreeMap<&ModulePath, usize> = nodes
        .iter()
        .enumerate()
        .map(|(i, owner)| (*owner, i))
        .collect();
    let is_added = |node: usize| node >= authored.len();
    let mut succ = vec![BTreeSet::new(); nodes.len()];
    for node in 1..authored.len() {
        succ[node - 1].insert(node);
    }
    let declaring = first_declaring(references);
    for (refs, reader) in references.iter().zip(unit_owners) {
        let Some(&reader) = reader.as_ref().and_then(|owner| index.get(*owner)) else {
            continue;
        };
        for binding in refs.referenced.difference(&refs.declared) {
            let Some(declarer) = declaring
                .get(binding.as_str())
                .and_then(|&unit| unit_owners[unit])
                .and_then(|owner| index.get(owner).copied())
            else {
                continue;
            };
            if declarer != reader && (is_added(declarer) || is_added(reader)) {
                succ[declarer].insert(reader);
            }
        }
    }
    let mut pred = vec![BTreeSet::new(); nodes.len()];
    for (from, targets) in succ.iter().enumerate() {
        for &to in targets {
            pred[to].insert(from);
        }
    }

    // An added owner is due before the earliest authored owner that
    // transitively reads it; authored owners are due at their own position.
    let mut due: Vec<usize> = (0..nodes.len())
        .map(|node| if is_added(node) { usize::MAX } else { node })
        .collect();
    loop {
        let mut changed = false;
        for node in authored.len()..nodes.len() {
            let earliest = succ[node].iter().map(|&reader| due[reader]).min();
            if let Some(earliest) = earliest.filter(|&earliest| earliest < due[node]) {
                due[node] = earliest;
                changed = true;
            }
        }
        if !changed {
            break;
        }
    }
    // An added owner precedes the authored owner it is due before.
    let key = |node: usize| (due[node], !is_added(node), node);

    let mut indegree: Vec<usize> = pred.iter().map(BTreeSet::len).collect();
    let mut ready: BTreeSet<_> = (0..nodes.len())
        .filter(|&node| indegree[node] == 0)
        .map(key)
        .collect();
    let mut placed = vec![false; nodes.len()];
    let mut order = Vec::with_capacity(nodes.len());
    let mut cycles = Vec::new();
    while order.len() < nodes.len() {
        let node = match ready.pop_first() {
            Some((.., node)) => node,
            None => {
                let cycle = find_cycle(&pred, &placed);
                let first = cycle
                    .iter()
                    .copied()
                    .filter(|&node| is_added(node))
                    .min_by_key(|&node| key(node))
                    .expect("authored owners alone form a chain");
                let start = cycle.iter().position(|&node| node == first).unwrap_or(0);
                cycles.push(OrderCycle {
                    owners: cycle[start..]
                        .iter()
                        .chain(&cycle[..start])
                        .map(|&node| nodes[node].clone())
                        .collect(),
                });
                first
            }
        };
        placed[node] = true;
        order.push(nodes[node].clone());
        for &reader in &succ[node] {
            indegree[reader] -= 1;
            if indegree[reader] == 0 && !placed[reader] {
                ready.insert(key(reader));
            }
        }
    }
    Priority { order, cycles }
}

/// Every unplaced node has an unplaced predecessor; walking predecessors
/// repeats a node, and the walk between the repeats is a cycle, returned in
/// dependency order.
fn find_cycle(pred: &[BTreeSet<usize>], placed: &[bool]) -> Vec<usize> {
    let mut node = placed
        .iter()
        .position(|&done| !done)
        .expect("unplaced node");
    let mut walk = Vec::new();
    let mut seen = BTreeMap::new();
    while !seen.contains_key(&node) {
        seen.insert(node, walk.len());
        walk.push(node);
        node = *pred[node]
            .iter()
            .find(|&&p| !placed[p])
            .expect("a stalled node has an unplaced predecessor");
    }
    let mut cycle = walk.split_off(seen[&node]);
    cycle.reverse();
    cycle
}

#[cfg(test)]
mod tests {
    use super::*;

    fn path(owner: &str) -> ModulePath {
        ModulePath::parse(owner, "").unwrap()
    }

    type Unit<'a> = (Option<&'a str>, &'a [&'a str], &'a [&'a str]);

    /// A unit's owner and the bindings it declares and reads.
    fn u<'a>(
        owner: Option<&'a str>,
        declared: &'a [&'a str],
        referenced: &'a [&'a str],
    ) -> Unit<'a> {
        (owner, declared, referenced)
    }

    fn place(authored: &[&str], added: &[&str], units: &[Unit]) -> (Vec<String>, Vec<Vec<String>>) {
        let set = |names: &[&str]| names.iter().map(|s| (*s).to_owned()).collect();
        let authored: Vec<_> = authored.iter().map(|o| path(o)).collect();
        let added: Vec<_> = added.iter().map(|o| path(o)).collect();
        let owners: Vec<_> = units.iter().map(|(o, ..)| o.map(path)).collect();
        let unit_owners: Vec<_> = owners.iter().map(Option::as_ref).collect();
        let references: Vec<_> = units
            .iter()
            .map(|(_, declared, referenced)| UnitReferences {
                declared: set(declared),
                referenced: set(referenced),
            })
            .collect();
        let priority = place_added_owners(&authored, &added, &unit_owners, &references);
        let show = |owners: &[ModulePath]| owners.iter().map(ToString::to_string).collect();
        (
            show(&priority.order),
            priority.cycles.iter().map(|c| show(&c.owners)).collect(),
        )
    }

    #[test]
    fn an_unread_added_owner_follows_the_authored_order() {
        let (order, cycles) = place(
            &["a", "b"],
            &["new"],
            &[
                u(Some("a"), &["x"], &[]),
                u(Some("new"), &["y"], &["x"]),
                u(Some("b"), &["z"], &["x"]),
            ],
        );
        assert_eq!(order, ["a", "b", "new"]);
        assert!(cycles.is_empty());
    }

    #[test]
    fn an_added_owner_and_what_it_reads_precede_their_first_reader() {
        // `b` reads `top`, which reads `base`; `top` reads authored `a`.
        let (order, cycles) = place(
            &["a", "b", "c"],
            &["top", "base"],
            &[
                u(Some("a"), &["x"], &[]),
                u(Some("b"), &["y"], &["t"]),
                u(Some("c"), &["z"], &[]),
                u(Some("base"), &["s"], &[]),
                u(Some("top"), &["t"], &["s", "x"]),
            ],
        );
        assert_eq!(order, ["a", "base", "top", "b", "c"]);
        assert!(cycles.is_empty());
    }

    #[test]
    fn an_authored_order_violation_is_left_alone() {
        // `a` reads authored `b`: a `later` gap, not a reorder.
        let (order, cycles) = place(
            &["a", "b"],
            &[],
            &[u(Some("a"), &["x"], &["y"]), u(Some("b"), &["y"], &[])],
        );
        assert_eq!(order, ["a", "b"]);
        assert!(cycles.is_empty());
    }

    #[test]
    fn a_cycle_is_reported_and_broken_at_its_added_owner() {
        // `new` reads `b`; `a`, authored before `b`, reads `new`.
        let (order, cycles) = place(
            &["a", "b"],
            &["new"],
            &[
                u(Some("a"), &["x"], &["n"]),
                u(Some("b"), &["y"], &[]),
                u(Some("new"), &["n"], &["y"]),
            ],
        );
        assert_eq!(order, ["new", "a", "b"]);
        assert_eq!(cycles, [["new", "a", "b"]]);
    }
}
