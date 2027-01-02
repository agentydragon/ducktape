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
            Self::start_with_timer_limit(source, tools_json, max_pending, 8)
        }

        fn start_with_timer_limit(
            source: &str,
            tools_json: &[u8],
            max_pending: usize,
            max_timers: usize,
        ) -> Self {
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
                max_timers,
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
    fn pending_timer_limit_releases_slots_on_clear_and_fire() {
        let mut cell = Cell::start_with_timer_limit(
            r#"
                const cleared = setTimeout(() => text("unexpected timer"));
                try {
                    setTimeout(() => text("unexpected timer"));
                    throw new Error("expected a timer limit");
                } catch (error) {
                    text(error.message);
                }
                clearTimeout(cleared);
                await new Promise(resolve => setTimeout(resolve));
                const reused = setTimeout(() => text("unexpected timer"));
                clearTimeout(reused);
                text("slot reused");
            "#,
            b"[]",
            2,
            1,
        );
        let Some(FromIsolate::Request {
            id: cleared,
            request: Request::Timer(_),
        }) = cell.requests.blocking_recv()
        else {
            panic!("missing first timer");
        };
        cell.expect_text("Code Mode pending timer limit exceeded");
        assert!(matches!(
            cell.requests.blocking_recv(),
            Some(FromIsolate::Abandon(id)) if id == cleared
        ));
        let Some(FromIsolate::Request {
            id: fired,
            request: Request::Timer(_),
        }) = cell.requests.blocking_recv()
        else {
            panic!("clearing the timer did not release a slot");
        };
        cell.acknowledge(fired, None);
        let Some(FromIsolate::Request {
            id: reused,
            request: Request::Timer(_),
        }) = cell.requests.blocking_recv()
        else {
            panic!("firing the timer did not release a slot");
        };
        assert!(matches!(
            cell.requests.blocking_recv(),
            Some(FromIsolate::Abandon(id)) if id == reused
        ));
        cell.expect_text("slot reused");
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
                max_timers: 8,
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
            max_timers: 8,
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
    fn process_helpers_drain_release_and_resume_at_the_deadline() {
        use serde_json::{Value, json};
        use std::sync::mpsc;
        use tokio::sync::{mpsc as async_mpsc, oneshot};
        use transport::Callback;

        let (answers, inbound) = mpsc::channel();
        let (outbound, mut requests) = async_mpsc::unbounded_channel();
        let (started, handle) = oneshot::channel();
        let catalog: Vec<_> = [
            "GetExecutor",
            "StartProcess",
            "ReadProcess",
            "ReleaseProcess",
            "WriteProcess",
        ]
        .map(|method| {
            json!({
                "name": format!("processes__{method}"),
                "tool_name": {"name": method, "namespace": "processes"},
            })
        })
        .into();
        let worker = std::thread::spawn(move || {
            super::run(
                super::Input {
                    source: r#"
                        let now = 1000;
                        Date.now = () => now;
                        const environmentUid = "fixture-env";
                        const cwd = "/fixture 100%/#?";
                        const first = await processes.run("fixture command", {environmentUid, cwd, deadline: 5000});
                        if (first.handle !== null || first.output.stdout !== "🚀next" || first.output.stderr !== "err" ||
                            first.output.next_offset !== "9007199254741000" || first.output.skipped_bytes !== "6" ||
                            first.output.exit_code !== 7 || !first.output.closed || first.output.more) {
                            throw Error(JSON.stringify(first));
                        }

                        const rawRead = tools.processes__ReadProcess;
                        tools.processes__ReadProcess = async (args) => {
                            const reply = await rawRead(args);
                            now = 1375;
                            return reply;
                        };
                        const partial = await processes.run(["fixture-program", "arg with spaces"], {
                            environmentUid, cwd, deadline: 1375, pipeStdin: true, idleTimeout: "3s",
                        });
                        tools.processes__ReadProcess = rawRead;
                        if (partial.handle?.environment_uid !== environmentUid || partial.handle?.offset !== "5" ||
                            partial.output.stdout !== "hello" || partial.output.closed) throw Error(JSON.stringify(partial));
                        const saved = JSON.parse(JSON.stringify(partial.handle));
                        await processes.write(saved, "fixture input\n", {closeStdin: true});
                        const polled = await processes.poll(saved);
                        if (polled.output.stderr !== "ack" || polled.handle.offset !== "8") throw Error(JSON.stringify(polled));
                        const final = await processes.collect(polled.handle, {deadline: 3000});
                        if (final.handle.offset !== "8" || !final.output.closed || final.output.exit_code !== 0) {
                            throw Error(JSON.stringify(final));
                        }

                        const started = await processes.start(["another"], {environmentUid: "other-fixture-env", cwd});
                        if (started.handle.environment_uid !== "other-fixture-env" || started.handle.offset !== "0") {
                            throw Error(JSON.stringify(started));
                        }
                        try {
                            await processes.collect(started.handle, {deadline: 3000});
                            throw Error("collection should require a wait limit");
                        } catch (error) {
                            if (!error.message.includes("max_wait") || error.processResult?.handle?.process_id !== "fixture-third") {
                                throw error;
                            }
                        }
                        try {
                            await processes.poll(started.handle);
                            throw Error("poll should surface the RPC error");
                        } catch (error) {
                            if (error.rpcResult?.structuredContent?.rpc_error?.code !== "NOT_FOUND") throw error;
                        }
                    "#
                    .to_owned(),
                    session_id: "fixture-session".to_owned(),
                    tools_json: serde_json::to_vec(&catalog).unwrap(),
                    heap_bytes: 16 * 1024 * 1024,
                    external_bytes: 4096,
                    max_pending: 4,
                    max_timers: 8,
                },
                started,
                outbound,
                inbound,
            )
        });
        handle.blocking_recv().unwrap();

        let base = json!({"environment_uid":"fixture-env", "process_id":"fixture-first"});
        let second = json!({"environment_uid":"fixture-env", "process_id":"fixture-second"});
        let cwd = "file:///fixture%20100%25/%23%3F";
        let config = json!({"shell_path":"/fixture/shell", "start_wait":"0.125s", "max_wait":"1.5s", "max_idle_timeout":"17s"});
        let add = |base: &Value, fields: Value| {
            let mut args = base.as_object().unwrap().clone();
            args.extend(fields.as_object().unwrap().clone());
            Value::Object(args)
        };
        for (method, args, response) in [
            (
                "GetExecutor",
                json!({"environment_uid":"fixture-env"}),
                config,
            ),
            (
                "StartProcess",
                json!({"environment_uid":"fixture-env", "argv":["/fixture/shell", "-c", "fixture command"], "cwd":cwd, "idle_timeout":"17s", "wait":"0.125s"}),
                json!({"process_id":"fixture-first", "output":{"stdout":"🚀", "next_offset":"9007199254740993", "skipped_bytes":"4", "closed":true, "more":true, "exit_code":7}}),
            ),
            (
                "ReadProcess",
                add(&base, json!({"offset":"9007199254740993", "wait":"1.5s"})),
                json!({"output":{"stdout":"next", "stderr":"err", "next_offset":"9007199254741000", "skipped_bytes":"2", "closed":true, "exit_code":7}}),
            ),
            ("ReleaseProcess", base.clone(), json!({})),
            (
                "StartProcess",
                json!({"environment_uid":"fixture-env", "argv":["fixture-program", "arg with spaces"], "cwd":cwd, "idle_timeout":"3s", "wait":"0.125s", "pipe_stdin":true}),
                json!({"process_id":"fixture-second", "output":{}}),
            ),
            (
                "ReadProcess",
                add(&second, json!({"offset":"0", "wait":"0.375s"})),
                json!({"output":{"stdout":"hello", "next_offset":"5"}}),
            ),
            (
                "WriteProcess",
                add(
                    &second,
                    json!({"text":"fixture input\n", "close_stdin":true}),
                ),
                json!({}),
            ),
            (
                "ReadProcess",
                add(&second, json!({"offset":"5", "wait":"0s"})),
                json!({"output":{"stderr":"ack", "next_offset":"8"}}),
            ),
            (
                "ReadProcess",
                add(&second, json!({"offset":"8", "wait":"1.5s"})),
                json!({"output":{"next_offset":"8", "closed":true, "exit_code":0}}),
            ),
            (
                "GetExecutor",
                json!({"environment_uid":"other-fixture-env"}),
                json!({"max_idle_timeout":"6s"}),
            ),
            (
                "StartProcess",
                json!({"environment_uid":"other-fixture-env", "argv":["another"], "cwd":cwd, "idle_timeout":"6s"}),
                json!({"process_id":"fixture-third", "output":{}}),
            ),
            (
                "ReadProcess",
                json!({"environment_uid":"other-fixture-env", "process_id":"fixture-third", "offset":"0", "wait":"0s"}),
                json!({"rpc_error":{"code":"NOT_FOUND", "message":"process not found"}}),
            ),
        ] {
            let Some(super::FromIsolate::Request {
                id,
                request:
                    super::Request::Callback(Callback::Tool {
                        namespace,
                        name,
                        arguments_json,
                    }),
            }) = requests.blocking_recv()
            else {
                panic!("missing {method} callback");
            };
            assert_eq!(namespace.as_deref(), Some("processes"));
            assert_eq!(name, method);
            assert_eq!(
                serde_json::from_slice::<Value>(&arguments_json).unwrap(),
                json!({"arguments":args})
            );
            answers
                .send(super::ToIsolate::Result {
                    id,
                    answer: Ok(Some(
                        serde_json::to_vec(&json!({"structuredContent":response})).unwrap(),
                    )),
                })
                .unwrap();
        }
        assert!(requests.blocking_recv().is_none(), "unexpected extra RPC");
        worker.join().unwrap().unwrap();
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
                    max_timers: 8,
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
                max_timers: 8,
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
