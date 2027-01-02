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
    use std::sync::mpsc;
    use std::thread::{self, JoinHandle};

    use tokio::sync::{mpsc as async_mpsc, oneshot};
    use transport::{Callback, OutputContent};

    use super::{FromIsolate, Input, Request, ToIsolate};

    struct Cell {
        requests: async_mpsc::UnboundedReceiver<FromIsolate>,
        results: mpsc::Sender<ToIsolate>,
        worker: JoinHandle<anyhow::Result<()>>,
    }

    impl Cell {
        fn start(source: &str, tools_json: &[u8], max_pending: usize) -> Self {
            let (results, inbound) = mpsc::channel();
            let (outbound, requests) = async_mpsc::unbounded_channel();
            let (started, handle) = oneshot::channel();
            let input = Input {
                source: source.to_owned(),
                session_id: "fixture-session".to_owned(),
                tools_json: tools_json.to_vec(),
                heap_bytes: 16 * 1024 * 1024,
                external_bytes: 4096,
                max_pending,
            };
            let worker = thread::spawn(move || super::run(input, started, outbound, inbound));
            handle.blocking_recv().unwrap();
            Self {
                requests,
                results,
                worker,
            }
        }

        fn acknowledge(&self, id: u64, answer: Option<Vec<u8>>) {
            self.results
                .send(ToIsolate::Result {
                    id,
                    answer: Ok(answer),
                })
                .unwrap();
        }

        fn expect_text(&mut self, expected: &str) {
            let Some(FromIsolate::Request {
                id,
                request: Request::Callback(Callback::Output(output)),
            }) = self.requests.blocking_recv()
            else {
                panic!("missing output callback");
            };
            assert_eq!(
                output.content,
                Some(OutputContent::Text(expected.to_owned()))
            );
            self.acknowledge(id, None);
        }

        fn finish(mut self) {
            self.worker.join().unwrap().unwrap();
            assert!(self.requests.blocking_recv().is_none());
        }
    }

    #[test]
    fn synchronous_outputs_above_the_cap_arrive_in_dispatch_order() {
        let mut cell = Cell::start("for (let i = 0; i < 20; i++) text(i);", b"[]", 4);
        for i in 0..20 {
            cell.expect_text(&i.to_string());
        }
        cell.finish();
    }

    #[test]
    fn promise_all_resolves_tool_calls_above_the_cap() {
        let mut cell = Cell::start(
            r#"
                const values = await Promise.all(Array.from({ length: 10 }, (_, i) => tools.fixture_echo({ i })));
                text(values.map(({ i }) => i).join(","));
            "#,
            br#"[{"name":"fixture_echo","tool_name":{"name":"fixture_echo","namespace":null}}]"#,
            4,
        );
        for i in 0..10 {
            let Some(FromIsolate::Request {
                id,
                request:
                    Request::Callback(Callback::Tool {
                        name,
                        arguments_json,
                        ..
                    }),
            }) = cell.requests.blocking_recv()
            else {
                panic!("missing tool callback");
            };
            assert_eq!(name, "fixture_echo");
            assert_eq!(arguments_json, format!(r#"{{"i":{i}}}"#).as_bytes());
            cell.acknowledge(id, Some(arguments_json));
        }
        cell.expect_text("0,1,2,3,4,5,6,7,8,9");
        cell.finish();
    }

    #[test]
    fn exit_drains_required_output_without_starting_queued_tools() {
        let mut cell = Cell::start(
            r#"
                void tools.fixture_echo({ i: 0 });
                void tools.fixture_echo({ i: 1 });
                text("required output");
                exit();
            "#,
            br#"[{"name":"fixture_echo","tool_name":{"name":"fixture_echo","namespace":null}}]"#,
            1,
        );
        let Some(FromIsolate::Request {
            id,
            request: Request::Callback(Callback::Tool { arguments_json, .. }),
        }) = cell.requests.blocking_recv()
        else {
            panic!("missing first tool callback");
        };
        assert_eq!(arguments_json, br#"{"i":0}"#);
        cell.acknowledge(id, Some(arguments_json));
        cell.expect_text("required output");
        cell.finish();
    }

    #[test]
    fn pending_timer_does_not_take_a_callback_slot() {
        let mut cell = Cell::start(
            r#"
                const timer = setTimeout(() => text("timer output"));
                text("first output");
                text("second output");
                clearTimeout(timer);
                exit();
            "#,
            b"[]",
            1,
        );
        let Some(FromIsolate::Request {
            id,
            request: Request::Timer(_),
        }) = cell.requests.blocking_recv()
        else {
            panic!("missing timer");
        };
        // Leave the timer unsettled. The first output still reaches the reactor
        // while the timer is live and the second waits for its own slot.
        cell.expect_text("first output");
        assert!(
            matches!(cell.requests.blocking_recv(), Some(FromIsolate::Abandon(abandoned)) if abandoned == id)
        );
        cell.expect_text("second output");
        cell.finish();
    }

    #[test]
    fn pinned_v8_initializes_with_its_sandbox() {
        super::initialize();
    }

    #[test]
    fn cell_globals_expose_read_only_session_id_without_console() {
        let (_results, inbound) = std::sync::mpsc::channel();
        let (outbound, _requests) = tokio::sync::mpsc::unbounded_channel();
        let (started, _handle) = tokio::sync::oneshot::channel();
        super::run(
            super::Input {
                source: r#"
                    if (sessionId !== "fixture-session") throw Error("wrong Session");
                    if (Reflect.set(globalThis, "sessionId", "other")) throw Error("writable Session ID");
                    if (typeof console !== "undefined") throw Error("console is exposed");
                    try {
                        console.log("fixture");
                        throw Error("expected a ReferenceError");
                    } catch (error) {
                        if (!(error instanceof ReferenceError)) throw error;
                    }
                "#
                .to_owned(),
                session_id: "fixture-session".to_owned(),
                tools_json: b"[]".to_vec(),
                heap_bytes: 16 * 1024 * 1024,
                external_bytes: 4096,
                max_pending: 4,
            },
            started,
            outbound,
            inbound,
        )
        .unwrap();
    }

    #[test]
    fn async_module_uses_the_worker_callbacks() {
        use std::sync::mpsc;
        use tokio::sync::{mpsc as async_mpsc, oneshot};
        use transport::{Callback, OutputContent};

        let (results, inbound) = mpsc::channel();
        let (outbound, mut requests) = async_mpsc::unbounded_channel();
        let (started, handle) = oneshot::channel();
        let mut worker = Some(std::thread::spawn(move || {
            let input = super::Input {
            source: r#"
                for (const [Buffer, feature] of [
                    [ArrayBuffer, "Resizable ArrayBuffers"],
                    [SharedArrayBuffer, "Growable SharedArrayBuffers"],
                ]) {
                    if (new Buffer(1).byteLength !== 1) throw Error("expected a fixed buffer");
                    let rejected;
                    try {
                        new Buffer(1, { maxByteLength: 4 });
                    } catch (error) {
                        rejected = error;
                    }
                    if (!(rejected instanceof TypeError) ||
                        rejected.message !== feature + " are unsupported in Code Mode") {
                        throw Error("expected a diagnostic for " + feature);
                    }
                }
                await store("fixture-key", {label:"fixture"});
                const saved = await load("fixture-key");
                const value = await tools.fixture_echo(saved);
                text(value.label);
            "#.to_owned(),
            session_id: "fixture-session".to_owned(),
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
                    assert_eq!(
                        output.content,
                        Some(OutputContent::Text("fixture".to_owned()))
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
        use transport::{Audio, Callback, GeneratedImage, Image, ImageDetail, OutputContent};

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
                        try {
                            image("data:image/png;base64,AQID", "fixture");
                            throw Error("expected invalid image detail rejection");
                        } catch (error) {
                            if (!(error instanceof TypeError) || !error.message.includes("Invalid image detail")) {
                                throw error;
                            }
                        }
                        image({mimeType:"image/png", data:"AQID", detail:"original"});
                        image({image_url:"data:image/png;base64,AQID", detail:"high"}, "low");
                        image("data:image/png;base64,AQID", "auto");
                        audio("data:audio/wav;base64,BAUG");
                        generatedImage({image_url:"data:image/png;base64,AQID", output_hint:"fixture hint"});
                    "#
                    .to_owned(),
                    session_id: "fixture-session".to_owned(),
                    tools_json: b"[]".to_vec(),
                    heap_bytes: 16 * 1024 * 1024,
                    external_bytes: 4096,
                    // All five media calls enqueue before the isolate processes acknowledgements.
                    max_pending: 5,
                },
                started,
                outbound,
                inbound,
            )
        });
        handle.blocking_recv().unwrap();
        for expected in [
            OutputContent::Image(Image {
                data_url: "data:image/png;base64,AQID".to_owned(),
                detail: ImageDetail::Original as i32,
            }),
            OutputContent::Image(Image {
                data_url: "data:image/png;base64,AQID".to_owned(),
                detail: ImageDetail::Low as i32,
            }),
            OutputContent::Image(Image {
                data_url: "data:image/png;base64,AQID".to_owned(),
                detail: ImageDetail::Auto as i32,
            }),
            OutputContent::Audio(Audio {
                data_url: "data:audio/wav;base64,BAUG".to_owned(),
            }),
            OutputContent::GeneratedImage(GeneratedImage {
                image: Some(Image {
                    data_url: "data:image/png;base64,AQID".to_owned(),
                    detail: ImageDetail::Unspecified as i32,
                }),
                output_hint: "fixture hint".to_owned(),
            }),
        ] {
            let Some(super::FromIsolate::Request {
                id,
                request: super::Request::Callback(Callback::Output(output)),
            }) = requests.blocking_recv()
            else {
                panic!("missing {expected:?} output");
            };
            assert_eq!(output.content, Some(expected));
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
                session_id: "fixture-session".to_owned(),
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
pub use isolate::{FromIsolate, Input, MemoryLimit, Request, ToIsolate, run};
