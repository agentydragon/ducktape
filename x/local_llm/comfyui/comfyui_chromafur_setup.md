# Chromafur Alpha on wyrm

[Chromafur Alpha](https://huggingface.co/lodestone-horizon/chromafur-alpha)
is a FLUX.1-dev fine-tune. The [Podman launcher](start-comfyui.sh) exposes
both RTX 5090s to one [CUDA 12.8 container](https://hub.docker.com/r/yanwk/comfyui-boot).
Budget **32 GB per GPU**. For independent workers, keep the launcher's mounts,
give each a different container name and bind GPU 0 to port 8188 and GPU 1
to 8189 (`--device nvidia.com/gpu=1 -p 8189:8188`).

## Before launch

- Check the `/wyrmhdd` mount. The launcher tests write access to
  `/wyrmhdd/comfyui/` **before** creating subdirectories.
- Under `/wyrmhdd/huggingface/hub/` both cache entries below need a
  `snapshots/<revision>/` directory. The script selects the first
  directory listed for each. Even the optional Pony lookup can abort
  startup under `set -euo pipefail`. A missing model file inside a
  snapshot silently skips that link.
  - `models--lodestone-horizon--chromafur-alpha` supplies the diffusion
    model, custom CLIP-L and `comfy-workflow.json`.
  - `models--LyliaEngine--Pony_Diffusion_V6_XL` supplies a separate SDXL
    checkpoint and VAE.
- For missing extras, [download-extras.sh](download-extras.sh) requires
  `HF_TOKEN` with access to [FLUX.1-dev](https://huggingface.co/black-forest-labs/FLUX.1-dev).
  It checks the token before looking for existing files. After an interrupted
  download, check file sizes. Even an empty file passes the existence check.

```bash
cd x/local_llm/comfyui
./download-extras.sh  # Once for T5, FLUX VAE and fallback CLIP-L
./start-comfyui.sh
```

Open <http://wyrm:8188> and load `chromafur.json` from the workflow browser.
The launcher copies the snapshot workflow to `/wyrmhdd/comfyui/workflows/`
only when absent. Check for local edits before refreshing it. That directory
maps to `/root/ComfyUI/user/default/workflows/`. Keep the read-only hub mount
at the same absolute path inside the container so model symlinks resolve.

## Workflow

Paths relative to `/wyrmhdd/comfyui/models/`.

| Node                 | Weights                                                                                    |
| -------------------- | ------------------------------------------------------------------------------------------ |
| Load Diffusion Model | `unet/chromafur-alpha_model.safetensors`                                                   |
| DualCLIPLoader       | `clip/chromafur-alpha_CLIP_L.safetensors` + `clip/t5xxl_fp16.safetensors` (~9.8 GB for T5) |
| VAE Decode           | `vae/ae.safetensors` (~335 MB)                                                             |

`clip/clip_l.safetensors` (~242 MB) is the fallback encoder.
Start at 1024×1024, Euler, 15–30 steps, FLUX guidance 4.
Use CFG 1 for speed or CFG 2–4 with **CFG Skip Steps 4** for coherence.
Use negative prompts only with CFG >1.

Give CLIP the first line and T5 both lines.

```text
image tags: anthro, wolf, male, blue fur, detailed, masterpiece
image captions: "A blue wolf with amber eyes stands in a forest clearing."
```

### Lower memory

For quantized weights, install ComfyUI-GGUF via
[ComfyUI-Manager](https://github.com/ltdrdata/ComfyUI-Manager) in
`/wyrmhdd/comfyui/custom_nodes/`. Expose the snapshot's
`GGUF/chromafur-alpha_model-<variant>.gguf` to the GGUF loader.
The launcher links only the safetensors model.

| Variant | Approximate file size |
| ------- | --------------------: |
| BF16    |                 24 GB |
| Q8_0    |                 13 GB |
| Q6_K    |                 10 GB |
| Q5_K_S  |                8.5 GB |
| Q4_K_S  |                  7 GB |

The [FP8 T5 encoder](https://huggingface.co/comfyanonymous/flux_text_encoders/resolve/main/t5xxl_fp8_e4m3fn.safetensors)
is ~4.9 GB. Select it in DualCLIPLoader. The launcher still checks for FP16.

## Sources

- [Chromafur Alpha on HuggingFace](https://huggingface.co/lodestone-horizon/chromafur-alpha)
- [Chromafur Alpha ComfyUI Workflow on Civitai](https://civitai.com/models/734928/chromafur-alpha-comfyui-workflow)
- [ComfyUI FLUX Examples](https://comfyanonymous.github.io/ComfyUI_examples/flux/)
- [ComfyUI Documentation](https://docs.comfy.org/tutorials/flux/flux-1-text-to-image)
- [ComfyUI-Nvidia-Docker](https://github.com/mmartial/ComfyUI-Nvidia-Docker) (CUDA 12.8+ for RTX 5090)
- [HOSTKEY Dual RTX 5090 Testing](https://huggingface.co/blog/HOSTKEY/more-5090-more-problems-testing-a-dual-nvidia-gpu)
- [ComfyUI FLUX Setup Guide](https://comfyui-wiki.com/en/tutorial/advanced/image/flux/flux-1-dev-t2i)
- [Flux Text Encoders](https://huggingface.co/comfyanonymous/flux_text_encoders)
- [ComfyUI extra_model_paths.yaml](https://github.com/comfyanonymous/ComfyUI/blob/master/extra_model_paths.yaml.example)
