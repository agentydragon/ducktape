# Wyrm2 checkpoint storage

Follow the [standing approval and SSD staging rules](../../AGENTS.md#wyrm2-inference-experiments).
The [VM disk map](../../cluster/terraform/main/proxmox-vms.tf) distinguishes NVMe
(root and `/games`) from HDD (`/tmp`, `/var/cache/agentydragon` and Tankshare).
Check actual mounts and free space before a run.

- [Basalt checkpoint storage](../../cluster/cdk8s/inference/README.md#checkpoint-storage) owns active paths and recovery instructions.
- [December 25 archive inventory](runs/2026_12_25_models/round5/README.md#storage-and-restoration) records the trial packs, their checksums and the 24-file Muse staging check. The old Tabby 3.18 bpw checkpoint was also parked at `/mnt/tankshare/llm-models/qwen38-exl3-318`.
- [Earlier download history](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/model_download_history.md) records previous paths. Check what is mounted and in use before relying on that inventory.
