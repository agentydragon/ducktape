//! Real aw-server fixtures for the importer tests: spawn source and destination
//! servers, seed buckets and read events back over REST.

use std::fs;
use std::net::TcpListener;
use std::path::Path;
use std::path::PathBuf;
use std::process::Child;
use std::process::Command;
use std::process::Stdio;
use std::sync::Once;
use std::time::Duration;

use aw_client_rust::AwClient;
use aw_importer::ImportOptions;
use aw_importer::connect;
use aw_importer::import_device_with_options;
use aw_models::Bucket;
use aw_models::BucketMetadata;
use aw_models::Event;
use chrono::DateTime;
use chrono::TimeDelta;
use runfiles::Runfiles;
use serde_json::Map;
use serde_json::Value;

/// `AwClient::new` takes a `SingleInstance` lock under the client's XDG cache dir;
/// point HOME/XDG_CACHE_HOME at a writable dir so it can't land on an unwritable
/// sandbox path. Done once (tests run single-threaded via `RUST_TEST_THREADS=1`).
fn client_env_setup() {
    static ONCE: Once = Once::new();
    ONCE.call_once(|| {
        let base = std::env::var("TEST_TMPDIR")
            .unwrap_or_else(|_| std::env::temp_dir().to_string_lossy().into_owned());
        let cache = PathBuf::from(&base).join("client-xdg-cache");
        fs::create_dir_all(&cache).unwrap();
        // SAFETY: single-threaded test process (RUST_TEST_THREADS=1), no concurrent env access.
        unsafe {
            std::env::set_var("HOME", &base);
            std::env::set_var("XDG_CACHE_HOME", &cache);
        }
    });
}

pub fn temp_root(tag: &str) -> PathBuf {
    let base = std::env::var("TEST_TMPDIR")
        .unwrap_or_else(|_| std::env::temp_dir().to_string_lossy().into_owned());
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_nanos();
    let dir = PathBuf::from(base).join(format!("aw-importer-{tag}-{}-{nanos}", std::process::id()));
    fs::create_dir_all(&dir).unwrap();
    dir
}

fn aw_server_bin() -> PathBuf {
    let runfiles = Runfiles::create().expect("runfiles");
    let rel = std::env::var("AW_SERVER_BIN").expect("AW_SERVER_BIN env set by the BUILD rule");
    runfiles
        .rlocation_from(&rel, "")
        .unwrap_or_else(|| panic!("aw_server_bin not in runfiles at {rel}"))
}

fn free_port() -> u16 {
    TcpListener::bind("127.0.0.1:0")
        .unwrap()
        .local_addr()
        .unwrap()
        .port()
}

/// A running aw-server child, killed when the guard drops.
pub struct ServerGuard {
    child: Child,
}

impl Drop for ServerGuard {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
    }
}

fn spawn_server(datadir: &Path, port: u16, api_key: Option<&str>) -> ServerGuard {
    fs::create_dir_all(datadir).unwrap();
    let mut command = Command::new(aw_server_bin());
    command
        .arg("--testing")
        .arg("--host")
        .arg("127.0.0.1")
        .arg("--port")
        .arg(port.to_string())
        .arg("--dbpath")
        .arg(datadir.join("aw.sqlite"))
        .env("HOME", datadir)
        .env("XDG_DATA_HOME", datadir.join("data"))
        .env("XDG_CONFIG_HOME", datadir.join("config"))
        .env("XDG_CACHE_HOME", datadir.join("cache"));
    // The api_key is config-file-only (no flag/env in aw-server), so when the test
    // wants a gated server it writes a minimal config and points --config at it.
    if let Some(key) = api_key {
        let config = datadir.join("aw-server.toml");
        fs::write(&config, format!("[auth]\napi_key = \"{key}\"\n")).unwrap();
        command.arg("--config").arg(config);
    }
    let child = command
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .expect("spawn aw-server");
    ServerGuard { child }
}

async fn wait_ready(client: &AwClient) {
    for _ in 0..300 {
        if client.get_buckets().await.is_ok() {
            return;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    panic!("aw-server did not become ready in time");
}

/// Start a fresh aw-server under `root/name` and return it plus a client. Keep the
/// guard in scope for the test's lifetime; dropping it stops the server. `name`
/// also names the client's single-instance lock, so every server in one test needs
/// a distinct name.
pub async fn aw_server(root: &Path, name: &str) -> (ServerGuard, AwClient) {
    aw_server_authed(root, name, None).await
}

/// Like `aw_server`, but the server requires `api_key` on every `/api/*` call
/// (except `/api/0/info`) and the returned client carries it as a bearer.
pub async fn aw_server_authed(
    root: &Path,
    name: &str,
    api_key: Option<&str>,
) -> (ServerGuard, AwClient) {
    client_env_setup();
    let port = free_port();
    let guard = spawn_server(&root.join(name), port, api_key);
    let url = format!("http://127.0.0.1:{port}");
    let client = connect(&url, api_key.map(str::to_string), name).expect("client");
    wait_ready(&client).await;
    (guard, client)
}

pub fn event(start_nanos: i64, end_nanos: i64, data: &str) -> Event {
    let data: Map<String, Value> = serde_json::from_str(data).expect("event data json");
    Event::new(
        DateTime::from_timestamp_nanos(start_nanos),
        TimeDelta::nanoseconds(end_nanos - start_nanos),
        data,
    )
}

/// Create a bucket on `client` and insert `events` into it. `insert_events` is a
/// plain insert (only `heartbeat` coalesces), so duplicate rows are stored as-is --
/// which is exactly the amplified state the importer must dedup.
pub async fn seed_bucket(
    client: &AwClient,
    id: &str,
    type_: &str,
    watcher: &str,
    hostname: &str,
    events: Vec<Event>,
) {
    let created = DateTime::from_timestamp(1_600_000_000, 0).unwrap();
    client
        .create_bucket(&Bucket {
            bid: None,
            id: id.to_string(),
            _type: type_.to_string(),
            client: watcher.to_string(),
            hostname: hostname.to_string(),
            created: Some(created),
            data: Map::new(),
            metadata: BucketMetadata::default(),
            events: None,
            last_updated: None,
        })
        .await
        .expect("create source bucket");
    if !events.is_empty() {
        client.insert_events(id, events).await.expect("seed events");
    }
}

pub async fn events(client: &AwClient, bucket_id: &str) -> Vec<Event> {
    client
        .get_events(bucket_id, None, None, None)
        .await
        .unwrap()
}

pub async fn import_device(
    source: &AwClient,
    dest: &AwClient,
    device: &str,
) -> Result<aw_importer::ImportSummary, aw_importer::ImportError> {
    import_device_with_options(source, dest, device, ImportOptions::default()).await
}

pub async fn import_device_with_options_for_test(
    source: &AwClient,
    dest: &AwClient,
    device: &str,
    options: ImportOptions,
) -> Result<aw_importer::ImportSummary, aw_importer::ImportError> {
    import_device_with_options(source, dest, device, options).await
}

pub fn runtime() -> tokio::runtime::Runtime {
    tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap()
}
