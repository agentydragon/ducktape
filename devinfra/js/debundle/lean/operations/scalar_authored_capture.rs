//! Capture the single configured source for the scalar fixture. Print its
//! original UTF-8 text, without adding a newline or reopening the source.
use anyhow::{Result, ensure};
use js_chunk::load_js_chunks;
use std::{env, io::Write, path::Path};

fn main() -> Result<()> {
    let [root, list] = <[_; 2]>::try_from(env::args_os().skip(1).collect::<Vec<_>>())
        .map_err(|_| anyhow::anyhow!("expected configured root and list"))?;
    let loaded = load_js_chunks(Path::new(&root), Path::new(&list))?;
    let [chunk] = &loaded.chunks[..] else {
        anyhow::bail!("expected exactly one configured source");
    };
    let [file] = &chunk.files[..] else {
        anyhow::bail!("expected exactly one chunk file");
    };
    ensure!(
        file.metadata.chunk_id == "main" && file.metadata.source_path == "main.js",
        "expected configured main.js"
    );
    let source = file
        .source()
        .ok_or_else(|| anyhow::anyhow!("expected captured source text"))?;
    std::io::stdout().lock().write_all(source.as_bytes())?;
    Ok(())
}
