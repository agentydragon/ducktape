use std::cell::RefCell;
use std::collections::{BTreeMap, HashMap};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::Receiver;

use serde::Deserialize;
use tokio::sync::{mpsc, oneshot};
use transport::{Audio, Callback, GeneratedImage, Image, ImageDetail, Output, OutputContent};

const BOOTSTRAP: &str = include_str!("bootstrap.js");
// The reactor normally retains its receiver until the isolate exits, even on Stop.
const REQUEST_CHANNEL_CLOSED: &str =
    "Code Mode worker stopped: its request channel to the supervisor is closed.";

#[derive(Debug)]
pub struct MemoryLimit;

impl std::fmt::Display for MemoryLimit {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("JavaScript memory limit exceeded")
    }
}

impl std::error::Error for MemoryLimit {}

#[derive(Deserialize)]
#[serde(tag = "op", rename_all = "snake_case")]
enum Operation {
    Tool {
        namespace: Option<String>,
        name: String,
        arguments_json: String,
    },
    Notify {
        text: String,
    },
    Text {
        data: String,
    },
    Image {
        data_url: String,
        detail: i32,
    },
    Audio {
        data_url: String,
    },
    GeneratedImage {
        data_url: String,
        detail: i32,
        #[serde(default)]
        output_hint: String,
    },
    Yield,
    Load {
        key: String,
    },
    Store {
        key: String,
        value_json: String,
    },
    Timer {
        millis: u64,
    },
}

pub enum Request {
    Callback(Callback),
    Timer(u64),
}

impl From<Operation> for Request {
    fn from(op: Operation) -> Self {
        Self::Callback(match op {
            Operation::Tool {
                namespace,
                name,
                arguments_json,
            } => Callback::Tool {
                namespace,
                name,
                arguments_json: arguments_json.into_bytes(),
            },
            Operation::Notify { text } => Callback::Notify(text),
            Operation::Text { data } => output(OutputContent::Text(data)),
            Operation::Image { data_url, detail } => {
                output(OutputContent::Image(Image { data_url, detail }))
            }
            Operation::Audio { data_url } => output(OutputContent::Audio(Audio { data_url })),
            Operation::GeneratedImage {
                data_url,
                detail,
                output_hint,
            } => output(OutputContent::GeneratedImage(GeneratedImage {
                image: Some(Image { data_url, detail }),
                output_hint,
            })),
            Operation::Yield => Callback::Yield,
            Operation::Load { key } => Callback::Load(key),
            Operation::Store { key, value_json } => Callback::Store {
                key,
                value_json: value_json.into_bytes(),
            },
            Operation::Timer { millis } => return Self::Timer(millis),
        })
    }
}

fn output(content: OutputContent) -> Callback {
    Callback::Output(Output {
        content: Some(content),
    })
}

pub enum ToIsolate {
    Result {
        id: u64,
        answer: Result<Option<Vec<u8>>, String>,
    },
    Stop,
}

pub enum FromIsolate {
    Request { id: u64, request: Request },
    Abandon(u64),
}

struct Pending {
    resolver: v8::Global<v8::PromiseResolver>,
    required: bool,
}

struct State {
    outbound: mpsc::UnboundedSender<FromIsolate>,
    pending: HashMap<u64, Pending>,
    // The worker reactor owns timers; they don't use supervisor callback slots.
    timers: HashMap<u64, v8::Global<v8::PromiseResolver>>,
    // IDs grow in dispatch order. Keep queued payloads on the V8 heap.
    queued: BTreeMap<u64, v8::Global<v8::String>>,
    required_failure: Option<String>,
    max_pending: usize,
    max_timers: usize,
    next: u64,
    exited: bool,
}

fn decode_operation(
    scope: &mut v8::PinScope<'_, '_>,
    encoded: v8::Local<v8::String>,
) -> serde_json::Result<Operation> {
    serde_json::from_str(&encoded.to_rust_string_lossy(scope))
}

fn send_request(state: &State, id: u64, op: Operation) -> anyhow::Result<()> {
    state
        .outbound
        .send(FromIsolate::Request {
            id,
            request: op.into(),
        })
        .map_err(|_| anyhow::anyhow!(REQUEST_CHANNEL_CLOSED))
}

// Called after a supervisor callback settles, before JS can dispatch another
// callback ahead of the queue.
fn refill(scope: &mut v8::PinScope<'_, '_>) -> anyhow::Result<()> {
    let (id, encoded) = {
        let mut state = scope
            .get_slot::<RefCell<State>>()
            .expect("Code Mode isolate state")
            .borrow_mut();
        let draining = state.exited || scope.is_execution_terminating();
        loop {
            let Some((id, encoded)) = state.queued.pop_first() else {
                return Ok(());
            };
            if !draining || state.pending[&id].required {
                break (id, encoded);
            }
            state.pending.remove(&id);
        }
    };
    let scope = std::pin::pin!(v8::HandleScope::new(scope));
    let scope = &mut scope.init();
    let encoded = v8::Local::new(scope, encoded);
    let op = decode_operation(scope, encoded)?;
    let state = scope
        .get_slot::<RefCell<State>>()
        .expect("Code Mode isolate state")
        .borrow();
    send_request(&state, id, op)
}

fn throw(scope: &mut v8::PinScope<'_, '_>, message: &str) {
    if let Some(message) = v8::String::new(scope, message) {
        let exception = v8::Exception::error(scope, message);
        scope.throw_exception(exception);
    }
}

fn dispatch(
    scope: &mut v8::PinScope<'_, '_>,
    args: v8::FunctionCallbackArguments<'_>,
    mut ret: v8::ReturnValue<'_, v8::Value>,
) {
    let Ok(encoded) = v8::Local::<v8::String>::try_from(args.get(0)) else {
        throw(scope, "invalid Code Mode operation");
        return;
    };
    let Ok(op) = decode_operation(scope, encoded) else {
        throw(scope, "invalid Code Mode operation data");
        return;
    };
    // Output and yield don't return a Promise to JavaScript, so cell completion
    // must wait for their acknowledgements. It must also wait for bare store()
    // and notify() calls or the final write or notification can be lost. Stop
    // draining a callback only if callers must await it or its effect can finish
    // after cell completion without the cell's lease.
    let required = matches!(
        op,
        Operation::Text { .. }
            | Operation::Image { .. }
            | Operation::Audio { .. }
            | Operation::GeneratedImage { .. }
            | Operation::Yield
            | Operation::Notify { .. }
            | Operation::Store { .. }
    );
    let Some(resolver) = v8::PromiseResolver::new(scope) else {
        return;
    };
    let (id, result) = {
        let mut state = scope
            .get_slot::<RefCell<State>>()
            .expect("Code Mode isolate state")
            .borrow_mut();
        state.next += 1;
        let id = state.next;
        let resolver = v8::Global::new(scope, resolver);
        let result = if matches!(op, Operation::Timer { .. }) {
            let result = if state.timers.len() >= state.max_timers {
                Err(anyhow::anyhow!("Code Mode pending timer limit exceeded"))
            } else {
                send_request(&state, id, op)
            };
            if result.is_ok() {
                state.timers.insert(id, resolver);
            }
            result
        } else {
            let result = if state.pending.len() - state.queued.len() >= state.max_pending {
                state.queued.insert(id, v8::Global::new(scope, encoded));
                Ok(())
            } else {
                send_request(&state, id, op)
            };
            if result.is_ok() {
                state.pending.insert(id, Pending { resolver, required });
            }
            result
        };
        (id, result)
    };
    if let Err(err) = result {
        throw(scope, &err.to_string());
        return;
    }
    let value = v8::BigInt::new_from_u64(scope, id);
    let result =
        v8::Array::new_with_elements(scope, &[value.into(), resolver.get_promise(scope).into()]);
    ret.set(result.into());
}

fn abandon(
    scope: &mut v8::PinScope<'_, '_>,
    args: v8::FunctionCallbackArguments<'_>,
    _: v8::ReturnValue<'_, v8::Value>,
) {
    let Ok(id) = v8::Local::<v8::BigInt>::try_from(args.get(0)) else {
        return;
    };
    let (id, _) = id.u64_value();
    let mut state = scope
        .get_slot::<RefCell<State>>()
        .expect("Code Mode isolate state")
        .borrow_mut();
    if state.timers.remove(&id).is_some() {
        let _ = state.outbound.send(FromIsolate::Abandon(id));
    }
}

fn exit(
    scope: &mut v8::PinScope<'_, '_>,
    _: v8::FunctionCallbackArguments<'_>,
    _: v8::ReturnValue<'_, v8::Value>,
) {
    scope
        .get_slot::<RefCell<State>>()
        .expect("Code Mode isolate state")
        .borrow_mut()
        .exited = true;
    scope.terminate_execution();
}

fn settle(
    scope: &mut v8::PinScope<'_, '_>,
    id: u64,
    result: Result<Option<Vec<u8>>, String>,
) -> anyhow::Result<()> {
    let (resolver, frees_callback_slot) = {
        let mut state = scope
            .get_slot::<RefCell<State>>()
            .expect("Code Mode isolate state")
            .borrow_mut();
        if let Some(Pending { resolver, required }) = state.pending.remove(&id) {
            if let Err(error) = &result
                && required
            {
                state.required_failure.get_or_insert_with(|| error.clone());
            }
            (resolver, true)
        } else if let Some(resolver) = state.timers.remove(&id) {
            (resolver, false)
        } else {
            return Ok(());
        }
    };
    if frees_callback_slot {
        // exit() terminates JS but still waits for required callbacks.
        refill(scope)?;
    }
    if scope.is_execution_terminating() {
        return Ok(());
    }
    let resolver = v8::Local::new(scope, resolver);
    match result {
        Ok(Some(bytes)) => {
            let value = std::str::from_utf8(&bytes)?;
            let value = v8::String::new(scope, value)
                .ok_or_else(|| anyhow::anyhow!("cannot allocate callback result"))?;
            let value = v8::json::parse(scope, value)
                .ok_or_else(|| anyhow::anyhow!("invalid callback JSON"))?;
            resolver.resolve(scope, value);
        }
        Ok(None) => {
            let undefined = v8::undefined(scope);
            resolver.resolve(scope, undefined.into());
        }
        Err(error) => {
            let error = v8::String::new(scope, &error)
                .ok_or_else(|| anyhow::anyhow!("cannot allocate callback error"))?;
            let error = v8::Exception::error(scope, error);
            resolver.reject(scope, error);
        }
    }
    Ok(())
}

pub struct Input {
    pub source: String,
    pub session_id: String,
    pub tools_json: Vec<u8>,
    pub heap_bytes: usize,
    pub external_bytes: usize,
    pub max_pending: usize,
    pub max_timers: usize,
}

unsafe extern "C" {
    fn agentplane_v8_external_quota(limit: usize) -> *mut v8::Allocator;
}

struct HeapBudget {
    limit: usize,
    exhausted: AtomicBool,
    isolate: Option<v8::IsolateHandle>,
}

unsafe extern "C" fn terminate_near_heap_limit(
    data: *mut std::ffi::c_void,
    current: usize,
    _: usize,
) -> usize {
    // SAFETY: run() owns the HeapBudget until after the isolate is disposed.
    let budget = unsafe { &*data.cast::<HeapBudget>() };
    budget.exhausted.store(true, Ordering::Relaxed);
    if let Some(isolate) = &budget.isolate {
        isolate.terminate_execution();
    }
    // Finishing the termination may allocate. V8 must never grow the heap
    // beyond the configured ceiling; if trapped there it can exit the process.
    budget.limit.max(current)
}

pub fn run(
    input: Input,
    started: oneshot::Sender<v8::IsolateHandle>,
    outbound: mpsc::UnboundedSender<FromIsolate>,
    inbound: Receiver<ToIsolate>,
) -> anyhow::Result<()> {
    super::initialize();
    // SAFETY: the shim uses the native allocator from the pinned V8 archive
    // and hands ownership of the quota wrapper to the isolate.
    let allocator = unsafe {
        v8::UniquePtr::from_raw(agentplane_v8_external_quota(input.external_bytes)).unwrap()
    };
    let mut heap_budget = Box::new(HeapBudget {
        limit: input.heap_bytes,
        exhausted: AtomicBool::new(false),
        isolate: None,
    });
    let mut isolate = v8::Isolate::new(
        v8::CreateParams::default()
            .heap_limits(0, input.heap_bytes - input.heap_bytes / 8)
            .array_buffer_allocator(allocator),
    );
    heap_budget.isolate = Some(isolate.thread_safe_handle());
    isolate.add_near_heap_limit_callback(
        terminate_near_heap_limit,
        std::ptr::from_mut(heap_budget.as_mut()).cast(),
    );
    isolate.set_microtasks_policy(v8::MicrotasksPolicy::Explicit);
    isolate.set_slot(RefCell::new(State {
        outbound,
        pending: HashMap::new(),
        timers: HashMap::new(),
        queued: BTreeMap::new(),
        required_failure: None,
        max_pending: input.max_pending,
        max_timers: input.max_timers,
        next: 0,
        exited: false,
    }));
    started
        .send(isolate.thread_safe_handle())
        .map_err(|_| anyhow::anyhow!("worker stopping"))?;

    let scope = std::pin::pin!(v8::HandleScope::new(&mut isolate));
    let scope = &mut scope.init();
    let context = v8::Context::new(scope, Default::default());
    let scope = &mut v8::ContextScope::new(scope, context);
    v8::tc_scope!(let scope, scope);
    let global = context.global(scope);
    let dispatch_fn = v8::Function::new(scope, dispatch)
        .ok_or_else(|| anyhow::anyhow!("cannot install dispatch"))?;
    let abandon_fn = v8::Function::new(scope, abandon)
        .ok_or_else(|| anyhow::anyhow!("cannot install timer cancellation"))?;
    let exit_fn =
        v8::Function::new(scope, exit).ok_or_else(|| anyhow::anyhow!("cannot install exit"))?;
    let session_id = v8::String::new(scope, &input.session_id)
        .ok_or_else(|| anyhow::anyhow!("cannot allocate Session ID"))?;
    let catalog = v8::String::new(scope, std::str::from_utf8(&input.tools_json)?)
        .ok_or_else(|| anyhow::anyhow!("cannot allocate tool catalog"))?;
    // The bootstrap uses the protobuf detail values without declaring a second enum.
    let image_details = serde_json::json!({
        "": ImageDetail::Unspecified as i32,
        "auto": ImageDetail::Auto as i32,
        "low": ImageDetail::Low as i32,
        "high": ImageDetail::High as i32,
        "original": ImageDetail::Original as i32,
    });
    let image_details = v8::String::new(scope, &image_details.to_string())
        .ok_or_else(|| anyhow::anyhow!("cannot allocate Code Mode image details"))?;
    for (name, value) in [
        ("__ap_session_id", session_id.into()),
        ("__ap_image_details", image_details.into()),
        ("__ap_dispatch", dispatch_fn.into()),
        ("__ap_abandon", abandon_fn.into()),
        ("__ap_exit", exit_fn.into()),
        ("__ap_tools", catalog.into()),
    ] {
        let key = v8::String::new(scope, name).expect("constant name fits");
        anyhow::ensure!(
            global.set(scope, key.into(), value) == Some(true),
            "cannot install Code Mode helpers"
        );
    }
    let helpers = v8::String::new(scope, BOOTSTRAP)
        .ok_or_else(|| anyhow::anyhow!("cannot allocate Code Mode helpers"))?;
    if v8::Script::compile(scope, helpers, None)
        .and_then(|script| script.run(scope))
        .is_none()
    {
        anyhow::bail!("cannot initialize Code Mode helpers");
    }

    let source = v8::String::new(scope, &input.source)
        .ok_or_else(|| anyhow::anyhow!("cannot allocate cell source"))?;
    let name = v8::String::new(scope, "cell").expect("constant name fits");
    let origin = v8::ScriptOrigin::new(
        scope,
        name.into(),
        0,
        0,
        false,
        0,
        None,
        false,
        false,
        true,
        None,
    );
    let mut source = v8::script_compiler::Source::new(source, Some(&origin));
    let module = v8::script_compiler::compile_module(scope, &mut source)
        .ok_or_else(|| anyhow::anyhow!("cannot compile JavaScript module"))?;
    let bound =
        module.instantiate_module(scope, |_context, _specifier, _attributes, _referrer| None);
    anyhow::ensure!(
        bound == Some(true),
        "JavaScript modules cannot import dependencies"
    );
    let evaluation = module.evaluate(scope);
    let evaluation = evaluation.and_then(|v| v8::Local::<v8::Promise>::try_from(v).ok());

    loop {
        scope.perform_microtask_checkpoint();
        let (exited, has_required, required_failure) = {
            let state = scope
                .get_slot::<RefCell<State>>()
                .expect("Code Mode isolate state")
                .borrow();
            (
                state.exited,
                state.pending.values().any(|p| p.required),
                state.required_failure.clone(),
            )
        };
        if heap_budget.exhausted.load(Ordering::Relaxed) {
            return Err(MemoryLimit.into());
        }
        if let Some(error) = required_failure {
            anyhow::bail!("{error}");
        }
        if exited {
            if !has_required {
                return Ok(());
            }
        } else if scope.is_execution_terminating() {
            anyhow::bail!("JavaScript execution terminated");
        } else {
            let Some(promise) = evaluation else {
                anyhow::bail!("JavaScript module evaluation failed");
            };
            match promise.state() {
                v8::PromiseState::Fulfilled if !has_required => return Ok(()),
                v8::PromiseState::Rejected if !has_required => {
                    let reason = promise.result(scope).to_rust_string_lossy(scope);
                    anyhow::bail!("{reason}");
                }
                _ => {}
            }
        }
        match inbound.recv()? {
            ToIsolate::Result { id, answer } => settle(scope, id, answer)?,
            ToIsolate::Stop => anyhow::bail!("JavaScript execution terminated"),
        }
    }
}
