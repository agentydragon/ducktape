//! Importing into a key-gated central aw-server, and large buckets that need several
//! insert batches.

use aw_importer::connect;
use aw_importer_servers::*;
use aw_models::Event;

#[test]
fn imports_into_a_key_gated_central() {
    // The central will sit behind a bearer-gated route in production; prove the
    // importer authenticates when its dest client carries the token.
    runtime().block_on(async {
        let root = temp_root("auth");
        let (_source_server, source) = aw_server(&root, "source").await;
        let (_dest_server, dest) = aw_server_authed(&root, "dest", Some("s3cr3t-key")).await;

        seed_bucket(
            &source,
            "aw-watcher-afk_localhost",
            "afkstatus",
            "aw-watcher-afk",
            "localhost",
            vec![event(
                1_000_000_000_000,
                2_000_000_000_000,
                r#"{"status":"afk"}"#,
            )],
        )
        .await;

        // The dest client carries the bearer, so writes are accepted.
        assert_eq!(
            import_device(&source, &dest, "rugged")
                .await
                .unwrap()
                .total_inserted(),
            1
        );
        assert_eq!(
            events(&dest, "rugged::aw-watcher-afk_localhost")
                .await
                .len(),
            1
        );

        // A client without the bearer is rejected -- so the import above passed
        // because it authenticated, not because the gate was off.
        let unauth = connect(&dest.baseurl.to_string(), None, "unauth").expect("client");
        assert!(
            unauth.get_buckets().await.is_err(),
            "api_key gate is not enforced"
        );
    });
}

#[test]
fn large_bucket_inserts_across_batches() {
    // The importer POSTs a bucket's new events in bounded batches so a first
    // backfill is many small requests, not one oversized one. Seed more than one
    // batch worth, prove they all land (across >1 POST), and prove a re-import
    // across batches still adds nothing.
    runtime().block_on(async {
        let root = temp_root("batch");
        let (_source_server, source) = aw_server(&root, "source").await;
        let (_dest_server, dest) = aw_server(&root, "dest").await;

        let n = aw_importer::INSERT_BATCH_SIZE + 50;
        let seeded: Vec<Event> = (0..n as i64)
            .map(|i| {
                let start = 1_000_000_000_000 + i * 1_000_000;
                event(start, start + 500_000, &format!(r#"{{"app":"a","n":{i}}}"#))
            })
            .collect();
        seed_bucket(
            &source,
            "aw-watcher-window_localhost",
            "currentwindow",
            "aw-watcher-window",
            "localhost",
            seeded,
        )
        .await;

        let summary = import_device(&source, &dest, "rugged").await.unwrap();
        assert_eq!(summary.total_inserted(), n);
        assert_eq!(
            events(&dest, "rugged::aw-watcher-window_localhost")
                .await
                .len(),
            n
        );

        // Re-import across batches is still idempotent.
        assert_eq!(
            import_device(&source, &dest, "rugged")
                .await
                .unwrap()
                .total_inserted(),
            0
        );
    });
}
