# mpd-llm

Lets the VMs use an LLM server on the Mac, such as mlx-serve, that listens on
loopback only. Optional; built and installed with `mpd-virt`.

Run `mpd-llm` on the Mac; it serves until Ctrl-C. In a VM:

```
curl http://10.161.0.1:11234/v1/models
```

No key is needed. Point an OpenAI-compatible client at
`http://10.161.0.1:11234/v1`.

## Options

| Option | Default | |
|---|---|---|
| `--listen` | `10.161.0.1:11234` | The Mac's `mpdnet` address, which exists while gw runs. mpd's firewall in a managed VM allows exactly this port. |
| `--upstream` | `http://127.0.0.1:11234` | The LLM server. |
| `--token-file` | `~/.mpd-virt/llm-token` | The server's API key. A file named here must exist; the default one is optional. |
| `--debug` | off | Prints every request and response in full, credentials redacted, with a note on which `Authorization` upstream gets. A request is shown as the VM sent it, before LoRA names are replaced. |
| `--version` | | Prints the version. |

## What is forwarded

Exact paths only, only from `10.161.0.0/16`, bodies up to 16 MiB. Anything
else gets 403, a wrong method 405.

Web pages are kept out, since `mpd-llm` would add the API key for them too:

- Requests from the Mac itself get 403. There, use the LLM server directly.
- Requests with an `Origin` header, which browsers add to cross-site requests,
  get 403. A web app in a VM calls `mpd-llm` from its server, not from
  JavaScript in the browser.

| Method | Paths |
|---|---|
| `GET` | `/health`, `/metrics`, `/metrics.json`, `/v1/models`, `/v1/loras` (answered by `mpd-llm` itself), `/v1/load-progress` |
| `POST` | `/v1/models/rescan`, `/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/images/generations`, `/v1/images/edits`, `/v1/video/generations` |

The server's other management endpoints (loading models, providers, caches)
are deliberately not on the list. `/v1/models/rescan` only makes mlx-serve look
through its own model folders again, for models downloaded since it started. `/v1/load-progress` only reports which models
are loading and how far; `mpd-llm` removes their paths on the Mac, and the
models `llm.json` hides from the VM.

**API key.** With `~/.mpd-virt/llm-token` (one line, 0600), `Authorization:
Bearer <key>` replaces whatever the VM sent, so the key stays on the Mac.
Without it, requests pass through as they are.

## llm.json

`~/.mpd-virt/llm.json` is optional and says which models and LoRAs each VM
sees. Both sections are optional too.

```json
{
  "models": {
    "rules": {
      "*":   { "deny": ["*"], "allow": ["mlx-community/*", "*/qwen*"] },
      "141": { "deny": ["*-4bit"], "allow": ["*/gemma*"] },
      "142": { "replace": "old-format.json" },
      "143": { "replace": "" }
    }
  },
  "loras": {
    "paths": {
      "flux/watercolor": { "path": "/Users/me/loras/wc_v3_final.safetensors", "models": ["*/flux*"], "scale_range": [0.6, 1.0], "trigger_words": ["wtrclr"] },
      "qwen/fast-8step": { "path": "/Users/me/loras/8step-fp32.safetensors", "models": ["*/qwen-image-8bit"], "steps": 8 },
      "krea/film-grain": "/Volumes/AI/grain.safetensors"
    },
    "rules": {
      "*":   { "deny": ["krea/*"] },
      "141": { "allow": ["krea/film-*"] }
    }
  }
}
```

Edits apply to the next request. A mistake in the file stops `mpd-llm` from
starting; made while it runs, the affected requests get 500 and the log line
says why.

### Rules and patterns

`*` applies to every VM; an exact `NNN` adds to it for that VM. Everything is
visible by default. The order is `*` deny, `*` allow, VM deny, VM allow, and
the last match wins.

A pattern matches the whole model id or LoRA name, ignoring case. `*` matches
anything, `/` included:

| Pattern | Matches |
|---|---|
| `mlx-community/*` | everything from a vendor |
| `*/qwen*` | a model from any vendor |
| `*qwen*` | the same, also without a vendor |
| `*-4bit` | a variant |

### Models

For testing clients against short lists, missing models or old formats; not
access control.

- Hidden models are left out of `GET /v1/models`, and a POST naming one gets
  OpenAI's 404 `model_not_found`. A POST naming no model is forwarded.
- `replace` names a file in `~/.mpd-virt/llm/`, served as `/v1/models` byte for
  byte, unfiltered, without asking upstream. `deny` and `allow` still decide
  which models POSTs may name. `""` gives a VM the real list back when `*`
  replaces it. Start from a real one, on the Mac:
  `curl http://127.0.0.1:11234/v1/models > ~/.mpd-virt/llm/x.json`.

### LoRAs

mlx-serve takes LoRAs as absolute paths on its own disk. `paths` gives them
names instead, one table for all VMs; `path` must be absolute. A VM sends names
where mlx-serve expects paths, in `lora_paths` or `lora_path` of
`/v1/images/generations`, `/v1/images/edits` and `/v1/video/generations`:

```json
{ "prompt": "…", "lora_paths": ["flux/watercolor"], "lora_scales": [0.8] }
```

`lora_scales` is forwarded as it is.

- Names match exactly, case included. A hidden or unknown name gets 404
  `lora_not_found`, and so does any path that is not itself a name.
- A name can be anything: `flux/` is only a convention, handy in rules. It may
  be the real path, which the VM then sees. Several names may share a file.
- **Without a `loras` section** the fields pass through, and a VM can name any
  file on the Mac: mlx-serve takes paths from its own machine only, but
  `mpd-llm` is on it.
- `models` (optional) are patterns of the models a LoRA fits, since it only
  works with its own base model. They only inform: a request with another
  model is forwarded. To keep a speed LoRA off a model with the speed-up built
  in (Turbo), list only the normal model.
- `scale` (optional) is the strength its author recommends, for a client to
  start from, and `scale_range` (optional) the `[from, to]` it works in, for a
  slider. With a range and no `scale`, `GET /v1/loras` gives the middle as
  `scale`. `mpd-llm` does not add it to requests: without `lora_scales`
  mlx-serve uses 1.0.
- `steps` (optional) marks a speed LoRA: the number of steps it is made for.
  It only informs too. A client should then offer that `steps`,
  `guidance_scale` 1 and scale 1.0, and allow one such LoRA at a time. LoRAs
  without it are ordinary ones, to be stacked and scaled freely.
- `trigger_words` (optional) are the words its training pictures were labelled
  with; many LoRAs do little unless the prompt has one. `mpd-llm` never
  changes the prompt: a client shows them, or adds one where the user sees it.
- Adapters served with mlx-serve's `--lora-module` are models, under the model
  rules.

#### GET /v1/loras

The LoRAs the VM may use, sorted by name. This endpoint is `mpd-llm`'s own;
OpenAI has none.

```json
{
  "object": "list",
  "data": [
    { "id": "flux/watercolor", "object": "lora", "models": ["mlx-community/FLUX.2-klein-4bit"], "scale": 0.8, "scale_range": [0.6, 1], "trigger_words": ["wtrclr"] },
    { "id": "krea/film-grain", "object": "lora" },
    { "id": "qwen/fast-8step", "object": "lora", "models": ["mlx-community/Qwen-Image-8bit"], "steps": 8 }
  ]
}
```

`models` holds the ids of matching models that this VM sees. `[]` means none of
them fits. No `models` means unknown: `llm.json` does not say, or the model
list could not be read (the log line says why). `steps` is there only for
speed LoRAs, the scale
fields and `trigger_words` only when `llm.json` has them.

#### Fake LoRAs for testing a UI

The files are not checked, so a long list needs only one real LoRA:

```json
"loras": {
  "paths": {
    "fake/works-a": { "path": "/Users/me/loras/style.safetensors", "models": ["*"] },
    "fake/works-b": { "path": "/Users/me/loras/style.safetensors", "models": ["*"] },
    "fake/missing-file": { "path": "/nope.safetensors", "models": ["*"] },
    "fake/fits-nothing": { "path": "/nope.safetensors", "models": ["no-such-model"] },
    "fake/unknown-fit": "/nope.safetensors"
  },
  "rules": {
    "*":   { "deny": ["fake/*"] },
    "141": { "allow": ["fake/*"] }
  }
}
```

Names sharing a file really generate, and their effects add up.

## Log

One line per request on stderr:

- the VM (`mpd-<NNN>` from the registry's `ip`, else the address), method and
  path, `model=` and `stream=` from a POST body, status, time, response size;
- `DENY` in front of refused requests;
- `models=3/12` (shown/all), `replaced=` and `loras=`: what `llm.json` did;
- `lora:` why LoRA fields were refused, `config:` what is wrong with
  `llm.json`, `upstream:` an upstream failure;
- `client-gone`: the client left before the answer ended.
