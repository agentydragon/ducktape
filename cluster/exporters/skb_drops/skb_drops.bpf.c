// Counts `skb:kfree_skb` (packets the kernel dropped, not consumed) by device and reason.
//
// The running kernel's BTF resolves struct offsets and reason numbers when the program loads.
// Reason numbers shift between kernel releases, so nothing here may depend on their local values.

typedef unsigned int u32;
typedef unsigned long long u64;

#define SEC(name) __attribute__((section(name), used))
#define __always_inline inline __attribute__((always_inline))

#define BPF_MAP_TYPE_HASH 1
#define BPF_NOEXIST 1

static void *(*const bpf_map_lookup_elem)(void *map, const void *key) = (void *)1;
static long (*const bpf_map_update_elem)(void *map, const void *key, const void *value, u64 flags) = (void *)2;

#pragma clang attribute push(__attribute__((preserve_access_index)), apply_to = record)
struct net_device {
    char name[16];
};
struct sk_buff {
    struct net_device *dev;
};
#pragma clang attribute pop

// Reasons reported by name. Every other one is OTHER, including the TCP protocol reasons, which
// describe normal socket behavior more than loss on a device.
#define REASONS(X)                                                                                                     \
    X(NOT_SPECIFIED)                                                                                                   \
    X(NO_SOCKET)                                                                                                       \
    X(SOCKET_RCVBUFF)                                                                                                  \
    X(SOCKET_BACKLOG)                                                                                                  \
    X(NETFILTER_DROP)                                                                                                  \
    X(OTHERHOST)                                                                                                       \
    X(IP_RPFILTER)                                                                                                     \
    X(IP_OUTNOROUTES)                                                                                                  \
    X(IP_INNOROUTES)                                                                                                   \
    X(UNHANDLED_PROTO)                                                                                                 \
    X(TC_INGRESS)                                                                                                      \
    X(TC_EGRESS)                                                                                                       \
    X(QDISC_DROP)                                                                                                      \
    X(QDISC_OVERLIMIT)                                                                                                 \
    X(QDISC_CONGESTED)                                                                                                 \
    X(CPU_BACKLOG)                                                                                                     \
    X(DEV_READY)                                                                                                       \
    X(FULL_RING)                                                                                                       \
    X(NOMEM)                                                                                                           \
    X(PKT_TOO_BIG)                                                                                                     \
    X(DUP_FRAG)                                                                                                        \
    X(FRAG_REASM_TIMEOUT)                                                                                              \
    X(FRAG_TOO_FAR)

#define DECLARE(name) SKB_DROP_REASON_##name,
enum skb_drop_reason { SKB_DROP_REASON_LOCAL_PLACEHOLDER, REASONS(DECLARE) };

// libbpf's bpf_core_enum_value_exists() and bpf_core_enum_value().
#define ENUM_EXISTS(value) __builtin_preserve_enum_value(*(enum skb_drop_reason *)value, 0)
#define ENUM_VALUE(value) __builtin_preserve_enum_value(*(enum skb_drop_reason *)value, 1)

// skb_drops.yaml repeats these sizes.
struct key {
    char device[16];
    char reason[24];
};

struct {
    int (*type)[BPF_MAP_TYPE_HASH];
    int (*max_entries)[1024];
    struct key *key;
    u64 *value;
} skb_drops_total SEC(".maps");

#define SET(field, text)                                                                                               \
    do {                                                                                                               \
        _Static_assert(sizeof(text) <= sizeof(field), "label too long");                                               \
        __builtin_memcpy(field, text, sizeof(text));                                                                   \
    } while (0)

static __always_inline int has_prefix(const char *name, const char *prefix, u32 length)
{
    for (u32 i = 0; i < length; i++) {
        if (name[i] != prefix[i]) {
            return 0;
        }
    }
    return 1;
}

// A whole-name match includes the terminating NUL.
#define IS(name, text) has_prefix(name, text, sizeof(text))
#define STARTS(name, text) has_prefix(name, text, sizeof(text) - 1)

// A closed set of labels bounds the series. It also absorbs garbage: `dev` shares storage with
// `dev_scratch`, so on an skb queued to a UDP socket it is not a device pointer.
static __always_inline void set_device(struct key *key, struct sk_buff *skb)
{
    struct net_device *dev = skb->dev;
    char name[16] = {};

    if (!dev) {
        SET(key->device, "none");
        return;
    }
    // Direct loads through a BTF pointer: a bad address reads as zero instead of faulting.
    for (u32 i = 0; i < sizeof(name); i++) {
        name[i] = dev->name[i];
    }
    if (IS(name, "eno1")) {
        SET(key->device, "eno1");
    } else if (IS(name, "nebula1")) {
        SET(key->device, "nebula1");
    } else if (IS(name, "cilium_vxlan")) {
        SET(key->device, "cilium_vxlan");
    } else if (IS(name, "cilium_host")) {
        SET(key->device, "cilium_host");
    } else if (IS(name, "cilium_net")) {
        SET(key->device, "cilium_net");
    } else if (IS(name, "lo")) {
        SET(key->device, "lo");
    } else if (STARTS(name, "lxc")) {
        SET(key->device, "lxc");
    } else {
        SET(key->device, "other");
    }
}

static __always_inline void set_reason(struct key *key, u32 reason)
{
#define MATCH(name)                                                                                                    \
    if (ENUM_EXISTS(SKB_DROP_REASON_##name) && reason == ENUM_VALUE(SKB_DROP_REASON_##name)) {                         \
        SET(key->reason, #name);                                                                                       \
        return;                                                                                                        \
    }
    REASONS(MATCH)
    SET(key->reason, "OTHER");
}

// Tracepoint arguments: skb, location, reason, and rx_sk on newer kernels.
SEC("tp_btf/kfree_skb")
int count_kfree_skb(u64 *ctx)
{
    struct key key = {};
    u64 one = 1;
    u64 *count;

    set_device(&key, (struct sk_buff *)ctx[0]);
    set_reason(&key, (u32)ctx[2]);

    count = bpf_map_lookup_elem(&skb_drops_total, &key);
    if (!count) {
        if (!bpf_map_update_elem(&skb_drops_total, &key, &one, BPF_NOEXIST)) {
            return 0;
        }
        // Another CPU inserted the key first.
        count = bpf_map_lookup_elem(&skb_drops_total, &key);
        if (!count) {
            return 0;
        }
    }
    __sync_fetch_and_add(count, 1);
    return 0;
}

char LICENSE[] SEC("license") = "GPL";
