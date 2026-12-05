//! Static spec-gap report over a resolved placement: owners that read a
//! top-level binding which would stay in the chunk when the owners are moved
//! in `import_order`. A moved module may not import from its leftover chunk
//! (<devinfra/js/debundle/lean/approaches/operations/README.md> § Static
//! spec-gap report).

use selector_ownership::UnitReferences;
use serde::Serialize;
use spec::ModulePath;
use std::collections::{BTreeMap, BTreeSet};

use super::ResolvedUnit;
use super::import_priority::OrderCycle;

/// Why a binding an owner reads is not in a module moved before it.
#[derive(Clone, Copy, Debug, Eq, Ord, PartialEq, PartialOrd, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum GapStatus {
    /// No owner claims the declaring unit: the spec leaves it in the chunk.
    Unclaimed,
    /// An owner later in `import_order` claims it: the order is wrong.
    Later,
}

/// One owner reading one binding that stays behind when it moves.
#[derive(Debug, Serialize)]
pub struct BackEdge {
    pub owner: ModulePath,
    /// Source spelling of the binding.
    pub binding: String,
    /// The resolver's readable name, when the declaring unit's owner names it.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub readable: Option<String>,
    /// First unit, in source order, declaring the binding.
    pub declaring_unit: usize,
    pub status: GapStatus,
    /// The owner of `declaring_unit`, for `later`.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub declared_by: Option<ModulePath>,
    /// The owner's units that read the binding.
    pub readers: Vec<usize>,
}

/// A maximal run of unclaimed units whose nearest claimed neighbours on both
/// sides belong to one owner: likely a selector gap mid-module.
#[derive(Debug, Serialize)]
pub struct Sandwich {
    pub owner: ModulePath,
    pub units: Vec<usize>,
    /// Whether the owner reads a binding the run declares (then it is also a back edge).
    pub read_by_owner: bool,
}

#[derive(Debug, Serialize)]
pub struct ChunkSpecGaps {
    pub chunk_id: String,
    pub back_edges: Vec<BackEdge>,
    pub sandwiched: Vec<Sandwich>,
    /// Owner cycles through proposal-added owners that no `import_order`
    /// satisfies; each shows up as a `later` back edge.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub order_cycles: Vec<OrderCycle>,
}

#[derive(Debug, Default, Serialize)]
pub struct SpecGapCounts {
    pub unclaimed: usize,
    pub later: usize,
    /// Distinct `(chunk, owner)` pairs with at least one back edge.
    pub owners: usize,
    pub sandwiched: usize,
}

#[derive(Debug, Serialize)]
pub struct SpecGaps {
    pub counts: SpecGapCounts,
    pub chunks: Vec<ChunkSpecGaps>,
}

impl SpecGaps {
    pub fn new(chunks: Vec<ChunkSpecGaps>) -> Self {
        let mut counts = SpecGapCounts::default();
        for chunk in &chunks {
            let mut owners = BTreeSet::new();
            for edge in &chunk.back_edges {
                owners.insert(&edge.owner);
                match edge.status {
                    GapStatus::Unclaimed => counts.unclaimed += 1,
                    GapStatus::Later => counts.later += 1,
                }
            }
            counts.owners += owners.len();
            counts.sandwiched += chunk.sandwiched.len();
        }
        Self { counts, chunks }
    }
}

/// The first unit, in source order, declaring each binding.
pub fn first_declaring(references: &[UnitReferences]) -> BTreeMap<&str, usize> {
    let mut first = BTreeMap::new();
    for (ordinal, unit) in references.iter().enumerate() {
        for binding in &unit.declared {
            first.entry(binding.as_str()).or_insert(ordinal);
        }
    }
    first
}

/// `units` and `references` are indexed by ordinal; `import_order` is the
/// order owners are moved in.
pub fn chunk_spec_gaps(
    chunk_id: &str,
    import_order: &[ModulePath],
    units: &[ResolvedUnit],
    references: &[UnitReferences],
    order_cycles: Vec<OrderCycle>,
) -> ChunkSpecGaps {
    let rank: BTreeMap<&ModulePath, usize> = import_order
        .iter()
        .enumerate()
        .map(|(i, owner)| (owner, i))
        .collect();
    let first_declaring = first_declaring(references);
    let mut edges = BTreeMap::<(&ModulePath, &str), BackEdge>::new();
    for (ordinal, (unit, refs)) in units.iter().zip(references).enumerate() {
        let Some(owner) = &unit.owner else { continue };
        for binding in refs.referenced.difference(&refs.declared) {
            let Some(&declaring) = first_declaring.get(binding.as_str()) else {
                continue;
            };
            let declared_by = units[declaring].owner.as_ref();
            let status = match declared_by {
                None => GapStatus::Unclaimed,
                Some(other) if rank[other] > rank[owner] => GapStatus::Later,
                Some(_) => continue,
            };
            edges
                .entry((owner, binding.as_str()))
                .or_insert_with(|| BackEdge {
                    owner: owner.clone(),
                    binding: binding.clone(),
                    readable: units[declaring].members.get(binding).cloned(),
                    declaring_unit: declaring,
                    status,
                    declared_by: declared_by.filter(|_| status == GapStatus::Later).cloned(),
                    readers: Vec::new(),
                })
                .readers
                .push(ordinal);
        }
    }
    let mut back_edges: Vec<_> = edges.into_values().collect();
    back_edges.sort_by(|a, b| {
        (rank[&a.owner], a.declaring_unit, &a.binding).cmp(&(
            rank[&b.owner],
            b.declaring_unit,
            &b.binding,
        ))
    });
    ChunkSpecGaps {
        chunk_id: chunk_id.to_owned(),
        sandwiched: sandwiched(units, references, &back_edges),
        back_edges,
        order_cycles,
    }
}

/// Units that declare nothing and read nothing (an `import`, an empty
/// statement) do not break a run.
fn sandwiched(
    units: &[ResolvedUnit],
    references: &[UnitReferences],
    back_edges: &[BackEdge],
) -> Vec<Sandwich> {
    let mut result = Vec::new();
    let mut previous: Option<&ModulePath> = None;
    let mut run = Vec::new();
    for (ordinal, (unit, refs)) in units.iter().zip(references).enumerate() {
        match &unit.owner {
            None => {
                if previous.is_some() && !(refs.declared.is_empty() && refs.referenced.is_empty()) {
                    run.push(ordinal);
                }
            }
            Some(owner) => {
                if previous == Some(owner) && !run.is_empty() {
                    let declared: BTreeSet<&str> = run
                        .iter()
                        .flat_map(|&i: &usize| references[i].declared.iter().map(String::as_str))
                        .collect();
                    result.push(Sandwich {
                        owner: owner.clone(),
                        read_by_owner: back_edges.iter().any(|edge| {
                            &edge.owner == owner && declared.contains(edge.binding.as_str())
                        }),
                        units: std::mem::take(&mut run),
                    });
                }
                run.clear();
                previous = Some(owner);
            }
        }
    }
    result
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn unit(ordinal: usize, owner: Option<&str>, members: &[(&str, &str)]) -> ResolvedUnit {
        ResolvedUnit {
            ordinal,
            owner: owner.map(|o| ModulePath::parse(o, "").unwrap()),
            members: members
                .iter()
                .map(|(a, b)| ((*a).to_owned(), (*b).to_owned()))
                .collect(),
        }
    }

    fn refs(declared: &[&str], referenced: &[&str]) -> UnitReferences {
        UnitReferences {
            declared: declared.iter().map(|s| (*s).to_owned()).collect(),
            referenced: referenced.iter().map(|s| (*s).to_owned()).collect(),
        }
    }

    #[test]
    fn classifies_unclaimed_and_later_declarations_and_finds_sandwiches() {
        let order = ["a", "b"].map(|o| ModulePath::parse(o, "").unwrap());
        // Owner `a` reads `y` (unclaimed, between two `a` units) and `z`
        // (owned by the later `b`); `b` reading `a`'s `x` is no gap.
        let units = [
            unit(0, Some("a"), &[("x", "ex")]),
            unit(1, None, &[]),
            unit(2, Some("a"), &[]),
            unit(3, Some("b"), &[("z", "zed")]),
        ];
        let references = [
            refs(&["x"], &["x", "y", "z"]),
            refs(&["y"], &[]),
            refs(&["w"], &["x", "y"]),
            refs(&["z"], &["z", "x"]),
        ];
        let gaps = chunk_spec_gaps("main", &order, &units, &references, Vec::new());
        assert_eq!(
            serde_json::to_value(&gaps).unwrap(),
            json!({
                "chunk_id": "main",
                "back_edges": [
                    {"owner": "a", "binding": "y", "declaring_unit": 1, "status": "unclaimed", "readers": [0, 2]},
                    {"owner": "a", "binding": "z", "readable": "zed", "declaring_unit": 3, "status": "later",
                     "declared_by": "b", "readers": [0]},
                ],
                "sandwiched": [{"owner": "a", "units": [1], "read_by_owner": true}],
            })
        );
        let report = SpecGaps::new(vec![gaps]);
        assert_eq!(
            serde_json::to_value(&report.counts).unwrap(),
            json!({"unclaimed": 1, "later": 1, "owners": 1, "sandwiched": 1})
        );
    }

    #[test]
    fn a_run_between_different_owners_is_not_sandwiched() {
        let order = ["a", "b"].map(|o| ModulePath::parse(o, "").unwrap());
        let units = [
            unit(0, Some("a"), &[]),
            unit(1, None, &[]),
            unit(2, Some("b"), &[]),
        ];
        let references = [refs(&["p"], &[]), refs(&["q"], &[]), refs(&["r"], &[])];
        let gaps = chunk_spec_gaps("main", &order, &units, &references, Vec::new());
        assert!(gaps.sandwiched.is_empty());
        assert!(gaps.back_edges.is_empty());
    }
}
