//! Game variant configuration.

pub struct Variant {
    pub name: &'static str,
    pub domain_description: &'static str,
    pub secret: &'static str,
    pub turn_limit: u32,
}

pub fn get_variant(name: &str) -> anyhow::Result<Variant> {
    match name {
        "states" => Ok(Variant {
            name: "states",
            domain_description: "a US state",
            secret: "New Mexico",
            turn_limit: 20,
        }),
        "wide" => Ok(Variant {
            name: "wide",
            domain_description: "a thing — could be anything: object, place, concept, activity, anything",
            secret: "a sourdough starter",
            turn_limit: 25,
        }),
        _ => anyhow::bail!("Unknown variant: {name}. Choose 'states' or 'wide'."),
    }
}
