//! Idempotent re-import and device separation, against two real aw-servers: a second
//! import of unchanged source data adds nothing, the source is only ever read, and
//! distinct devices whose watchers both report hostname `localhost` never merge.

use aw_importer_servers::*;
use serde_json::json;

#[test]
fn reimport_adds_nothing_and_leaves_source_untouched() {
    runtime().block_on(async {
        let root = temp_root("idem");
        let (_source_server, source) = aw_server(&root, "source").await;
        let (_dest_server, dest) = aw_server(&root, "dest").await;

        // AFK: repeated heartbeat rows for the same tuple (amplification); the store
        // must keep only the distinct tuples.
        seed_bucket(
            &source,
            "aw-watcher-afk_localhost",
            "afkstatus",
            "aw-watcher-afk",
            "localhost",
            vec![
                event(
                    1_000_000_000_000,
                    2_000_000_000_000,
                    r#"{"status":"not-afk"}"#,
                ),
                event(
                    1_000_000_000_000,
                    2_000_000_000_000,
                    r#"{"status":"not-afk"}"#,
                ),
                event(
                    1_000_000_000_000,
                    2_000_000_000_000,
                    r#"{"status":"not-afk"}"#,
                ),
                event(2_000_000_000_000, 3_000_000_000_000, r#"{"status":"afk"}"#),
            ],
        )
        .await;
        // Window: two rows with the same (start,end) whose data differs only in key
        // order -- the servers store both, sorted-key, so they read back identical
        // and collapse to one tuple.
        seed_bucket(
            &source,
            "aw-watcher-window_localhost",
            "currentwindow",
            "aw-watcher-window",
            "localhost",
            vec![
                event(
                    1_000_000_000_000,
                    1_500_000_000_000,
                    r#"{"app":"code","title":"a"}"#,
                ),
                event(
                    1_000_000_000_000,
                    1_500_000_000_000,
                    r#"{"title":"a","app":"code"}"#,
                ),
                event(
                    1_500_000_000_000,
                    2_000_000_000_000,
                    r#"{"app":"firefox","title":"b"}"#,
                ),
            ],
        )
        .await;

        let afk_before = source
            .get_event_count("aw-watcher-afk_localhost", None, None)
            .await
            .unwrap();
        let window_before = source
            .get_event_count("aw-watcher-window_localhost", None, None)
            .await
            .unwrap();
        assert_eq!(afk_before, 4);
        assert_eq!(window_before, 3);

        let summary = import_device(&source, &dest, "rugged")
            .await
            .expect("first import");
        assert_eq!(summary.total_inserted(), 4);
        assert_eq!(
            events(&dest, "rugged::aw-watcher-afk_localhost")
                .await
                .len(),
            2
        );
        assert_eq!(
            events(&dest, "rugged::aw-watcher-window_localhost")
                .await
                .len(),
            2
        );

        let second = import_device(&source, &dest, "rugged")
            .await
            .expect("second import");
        assert_eq!(second.total_inserted(), 0, "re-import must add nothing");
        assert_eq!(
            events(&dest, "rugged::aw-watcher-afk_localhost")
                .await
                .len(),
            2
        );
        assert_eq!(
            events(&dest, "rugged::aw-watcher-window_localhost")
                .await
                .len(),
            2
        );

        // Read-only source: the importer only ever GETs from the source server.
        assert_eq!(
            source
                .get_event_count("aw-watcher-afk_localhost", None, None)
                .await
                .unwrap(),
            afk_before
        );
        assert_eq!(
            source
                .get_event_count("aw-watcher-window_localhost", None, None)
                .await
                .unwrap(),
            window_before
        );
    });
}

#[test]
fn localhost_buckets_from_different_devices_stay_separate() {
    runtime().block_on(async {
        let root = temp_root("localhost");
        let (_rugged_server, rugged) = aw_server(&root, "rugged-src").await;
        let (_wyrm2_server, wyrm2) = aw_server(&root, "wyrm2-src").await;
        let (_dest_server, dest) = aw_server(&root, "dest").await;

        seed_bucket(
            &rugged,
            "aw-watcher-web-chrome_localhost",
            "web.tab.current",
            "aw-watcher-web",
            "localhost",
            vec![event(
                1_000_000_000_000,
                2_000_000_000_000,
                r#"{"url":"https://rugged.example"}"#,
            )],
        )
        .await;
        seed_bucket(
            &wyrm2,
            "aw-watcher-web-chrome_localhost",
            "web.tab.current",
            "aw-watcher-web",
            "localhost",
            vec![event(
                1_000_000_000_000,
                2_000_000_000_000,
                r#"{"url":"https://wyrm2.example"}"#,
            )],
        )
        .await;

        assert_eq!(
            import_device(&rugged, &dest, "rugged")
                .await
                .unwrap()
                .total_inserted(),
            1
        );
        assert_eq!(
            import_device(&wyrm2, &dest, "wyrm2")
                .await
                .unwrap()
                .total_inserted(),
            1
        );

        let buckets = dest.get_buckets().await.unwrap();
        let rugged_id = "rugged::aw-watcher-web-chrome_localhost";
        let wyrm2_id = "wyrm2::aw-watcher-web-chrome_localhost";
        assert!(buckets.contains_key(rugged_id));
        assert!(buckets.contains_key(wyrm2_id));
        // Provenance is the device id, not the source `localhost` hostname.
        assert_eq!(buckets[rugged_id].hostname, "rugged");
        assert_eq!(buckets[wyrm2_id].hostname, "wyrm2");

        let rugged_events = events(&dest, rugged_id).await;
        assert_eq!(rugged_events.len(), 1);
        assert_eq!(
            rugged_events[0].data.get("url").unwrap(),
            &json!("https://rugged.example")
        );
        let wyrm2_events = events(&dest, wyrm2_id).await;
        assert_eq!(wyrm2_events.len(), 1);
        assert_eq!(
            wyrm2_events[0].data.get("url").unwrap(),
            &json!("https://wyrm2.example")
        );
    });
}
