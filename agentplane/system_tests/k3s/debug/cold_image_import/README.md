# Cold image imports

The [KubeVirt profile](vm_image_reuse_2026_12_25.md)
compares a fresh image store with reuse and measures containerd's disk waits.
The [PR sample](vm_pr_attempts_2026_12_25.csv) records each distinct remote attempt.

The [unpacked seed probe](unpacked_vm_seed_2026_12_25.md) measures the cost of
restoring seven already-unpacked images with a cold and a resident worker cache.

## Earlier guest-root image import

The profile compares Python stream buffering with CPU in the `ctr` client and containerd. It records measurements, exact source bases, and patch hashes. [Producer and client profile](cold_import_producer.md)

- Producer comparison. [Control patch](cold_import_control.patch), [1 MiB buffer candidate](cold_import_buffer_candidate.patch)
- [Client profiling patch](cold_import_client_profile.patch)
- [Go symbol-table base override used to symbolize the client capture](cold_import_gosymtab_base.patch)
