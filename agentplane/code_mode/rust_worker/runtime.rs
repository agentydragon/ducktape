use std::sync::Once;

unsafe extern "C" {
    fn v8__V8__IsSandboxEnabled() -> bool;
}

pub fn initialize() {
    static INITIALIZE: Once = Once::new();
    INITIALIZE.call_once(|| {
        // V8 must not create threads before the calling thread enters Landlock.
        v8::V8::set_flags_from_string("--single-threaded");
        v8::V8::initialize_platform(v8::new_single_threaded_default_platform(false).make_shared());
        v8::V8::initialize();
        // SAFETY: this entry point is supplied by the pinned V8 archive.
        // V8 is initialized before the query.
        assert!(
            unsafe { v8__V8__IsSandboxEnabled() },
            "Code Mode requires a sandbox-enabled V8"
        );
    });
}

#[cfg(test)]
mod tests {
    #[test]
    fn pinned_v8_initializes_with_its_sandbox() {
        super::initialize();
    }

    #[test]
    fn async_module_uses_the_worker_callbacks() {
        use std::sync::mpsc;
        use tokio::sync::{mpsc as async_mpsc, oneshot};
        use transport::{Callback, OutputContent, OutputKind};

        let (results, inbound) = mpsc::channel();
        let (outbound, mut requests) = async_mpsc::unbounded_channel();
        let (started, handle) = oneshot::channel();
        let mut worker = Some(std::thread::spawn(move || {
            let input = super::Input {
            source: r#"
                if (new ArrayBuffer(1, { maxByteLength: 4 }).resizable) throw Error("unexpected resizable buffer");
                await store("fixture-key", {label:"fixture"});
                const saved = await load("fixture-key");
                const value = await tools.fixture_echo(saved);
                text(value.label);
            "#.to_owned(),
            tools_json: br#"[{"name":"fixture_echo","tool_name":{"name":"fixture_echo","namespace":null}}]"#.to_vec(),
            heap_bytes: 16 * 1024 * 1024,
            external_bytes: 4096,
            max_pending: 4,
        };
            super::run(input, started, outbound, inbound)
        }));
        handle.blocking_recv().unwrap();

        for expected in ["store", "load", "call", "output"] {
            let Some(super::FromIsolate::Request {
                id,
                request: super::Request::Callback(callback),
            }) = requests.blocking_recv()
            else {
                panic!(
                    "missing {expected} callback: {:?}",
                    worker.take().unwrap().join().unwrap()
                );
            };
            let answer = match (expected, callback) {
                ("store", Callback::Store { key, value_json }) => {
                    assert_eq!(key, "fixture-key");
                    assert_eq!(value_json, br#"{"label":"fixture"}"#);
                    None
                }
                ("load", Callback::Load(key)) => {
                    assert_eq!(key, "fixture-key");
                    Some(br#"{"label":"fixture"}"#.to_vec())
                }
                (
                    "call",
                    Callback::Tool {
                        namespace,
                        name,
                        arguments_json,
                    },
                ) => {
                    assert_eq!(namespace, None);
                    assert_eq!(name, "fixture_echo");
                    Some(arguments_json)
                }
                ("output", Callback::Output(output)) => {
                    assert_eq!(output.kind, OutputKind::Text as i32);
                    assert_eq!(
                        output.content,
                        Some(OutputContent::Data(b"fixture".to_vec()))
                    );
                    None
                }
                _ => panic!("wrong {expected} callback"),
            };
            results
                .send(super::ToIsolate::Result {
                    id,
                    answer: Ok(answer),
                })
                .unwrap();
        }
        worker.take().unwrap().join().unwrap().unwrap();
    }

    #[test]
    fn media_helpers_throw_before_dispatch_and_normalize_inline_media() {
        use std::sync::mpsc;
        use tokio::sync::{mpsc as async_mpsc, oneshot};
        use transport::{Callback, Media, MediaDetail, OutputContent, OutputKind};

        let (answers, inbound) = mpsc::channel();
        let (outbound, mut requests) = async_mpsc::unbounded_channel();
        let (started, handle) = oneshot::channel();
        let worker = std::thread::spawn(move || {
            super::run(
                super::Input {
                    source: r#"
                        for (const bad of [
                            () => image("https://fixture.invalid/image.png"),
                            () => image({image_url:"data:image/png;base64,!"}),
                            () => image({image_url:"data:image/png;base64,AQID", detail:"fixture"}),
                            () => audio({mimeType:"image/png", data:"BAUG"}),
                            () => generatedImage({image_url:"data:image/png;base64,AQID", output_hint:42}),
                        ]) {
                            let rejected = false;
                            try { bad(); } catch (error) { rejected = error instanceof TypeError; }
                            if (!rejected) throw Error("expected synchronous media rejection");
                        }
                        image({mimeType:"image/png", data:"AQID", _meta:{"codex/imageDetail":"original"}});
                        audio("data:audio/wav;base64,BAUG");
                        generatedImage({image_url:"data:image/png;base64,AQID", output_hint:"fixture hint"});
                    "#
                    .to_owned(),
                    tools_json: b"[]".to_vec(),
                    heap_bytes: 16 * 1024 * 1024,
                    external_bytes: 4096,
                    max_pending: 4,
                },
                started,
                outbound,
                inbound,
            )
        });
        handle.blocking_recv().unwrap();
        for (expected_kind, data_url, detail, output_hint) in [
            (
                OutputKind::Image,
                "data:image/png;base64,AQID",
                MediaDetail::Original,
                "",
            ),
            (
                OutputKind::Audio,
                "data:audio/wav;base64,BAUG",
                MediaDetail::Unspecified,
                "",
            ),
            (
                OutputKind::GeneratedImage,
                "data:image/png;base64,AQID",
                MediaDetail::Unspecified,
                "fixture hint",
            ),
        ] {
            let Some(super::FromIsolate::Request {
                id,
                request: super::Request::Callback(Callback::Output(output)),
            }) = requests.blocking_recv()
            else {
                panic!("missing {expected_kind:?} output");
            };
            assert_eq!(output.kind, expected_kind as i32);
            assert_eq!(
                output.content,
                Some(OutputContent::Media(Media {
                    data_url: data_url.to_owned(),
                    detail: detail as i32,
                    output_hint: output_hint.to_owned(),
                }))
            );
            answers
                .send(super::ToIsolate::Result {
                    id,
                    answer: Ok(None),
                })
                .unwrap();
        }
        worker.join().unwrap().unwrap();
        assert!(requests.blocking_recv().is_none());
    }

    #[test]
    fn live_buffers_are_charged_to_the_external_quota() {
        let (_results, inbound) = std::sync::mpsc::channel();
        let (outbound, _requests) = tokio::sync::mpsc::unbounded_channel();
        let (started, _handle) = tokio::sync::oneshot::channel();
        let err = super::run(
            super::Input {
                source: r#"
                globalThis.retained = new Uint8Array(3072);
                const second = new ArrayBuffer(2048);
                throw Error("unexpected backing store of " + second.byteLength);
            "#
                .to_owned(),
                tools_json: b"[]".to_vec(),
                heap_bytes: 16 * 1024 * 1024,
                external_bytes: 4096,
                max_pending: 4,
            },
            started,
            outbound,
            inbound,
        )
        .unwrap_err();
        assert_eq!(err.to_string(), "JavaScript memory limit exceeded");
    }
}

mod isolate;
pub use isolate::{FromIsolate, Input, Request, ToIsolate, run};
