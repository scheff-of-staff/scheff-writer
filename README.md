# scheff-writer

A writing surface for long-form pieces: a Markdown editor with live
preview, an AI **Transform** pass that polishes a draft in your own
voice, a writing-assistant chat, research **sources** attached to each
piece, image attachments and full revision history.

It works **standalone** against any folder of Markdown, and **with
[Scheff of Staff](https://github.com/scheff-of-staff/scheff-of-staff)**
by pointing it at the vault, where it owns each project's body and
its `sources/`, `revisions/`, `attachments/` and `chat.md`
(see the Scheff contracts, §1 and §3).

**What works.** Editor, preview, autosave and revision history,
Transform, chat, image paste, and sources (add by URL, pasted text or
PDF upload; remove) all work. Chat is also available as a JSON API
(`/api/v1/`).

## Run it

Locally, against any folder, with no sign-in (localhost only):

```
make run ROOT=~/writing
```

Then open http://127.0.0.1:8445. For Transform and chat, also set
`WRITER_LLM_URL`, `WRITER_LLM_KEY` and `WRITER_MODEL`
(see [config.example.env](config.example.env)).

As a container:

```
docker run --rm -p 127.0.0.1:8445:8445 \
  -e WRITER_ROOT=/data -e WRITER_TOKEN="$(openssl rand -hex 24)" \
  -e WRITER_LLM_URL=... -e WRITER_LLM_KEY=... -e WRITER_MODEL=... \
  -v ~/writing:/data ghcr.io/scheff-of-staff/scheff-writer:0.8.0
```

The container runs as a non-root user; give it a uid that can write
the mounted folder (`--user 1000:1000` or similar).

**Tailnet sign-in (0.7.0).** Behind [Tailscale Serve](https://tailscale.com/kb/1312/serve),
the writer can let one tailnet login in with no token to type, on every
device signed in to that login: phone and tablet as well as laptop.
Serve adds the visitor's login to each request it hands on
(`Tailscale-User-Login`) and drops any copy the visitor sent. Anything
else that can reach the writer could send that header too, so the
writer believes it only on a connection Serve made: one that arrives on
a network only the writer and the host are on, from that network's
gateway, which is where the host's connections come from.

```
WRITER_TAILNET_LOGIN=you@example.com
WRITER_TAILNET_PROXY=172.30.245.1
WRITER_TAILNET_NETWORK=172.30.245.0/29
```

The login turns it on and then needs the other two; the writer refuses
to start without them or on a proxy outside the network. In Docker,
make that network its own small bridge with a fixed subnet and gateway,
attach only the writer, publish the writer's port on the host's
loopback for Serve, and give the network the highest `gw_priority` so
the published port lands on it. Don't use a network other containers
share: one of them could answer for its gateway. If the connection
comes another way, the header is ignored and the sign-in page asks for
the token as before. The login is compared without regard to case, and
an RFC 2047 encoded value is decoded first.

The login opens the pages and their actions, like the session cookie.
It does not open `/api/v1/`, which takes `WRITER_API_TOKEN` only. Sign
out ends a cookie; a browser that the login lets in stays in.

## Your voice

Transform and chat write like *you* when you give them two things,
both in the reference folder (`<root>/06_Reference/`, or
`WRITER_REFERENCE_DIR`):

| File | What it is | Limit sent to the model |
|---|---|---|
| `profile.md` | A short description of who you are, what you write about, how your sentences sound, what you'd never write, and who reads you | first 4 KB of the body (front matter is not sent) |
| `tone/*.md` | Past pieces you wrote, one per file, raw Markdown | the 8 most recently modified files, 8 KB each, 32 KB in total |

Both are optional. The writer changes them only when you save a
reviewed voice from the **Your voice** page (below); Transform and chat
only read them. Without
them, Transform still polishes, just without your voice. The project
page shows what it found ("no profile.md", "3 tone samples").

**Setting it up**

1. Copy the template: Scheff of Staff ships one at
   [`vault-template/ScheffVault/06_Reference/profile.md`](https://github.com/scheff-of-staff/scheff-of-staff/blob/main/vault-template/ScheffVault/06_Reference/profile.md),
   with sections for background, topics, sentence-level voice, words
   you'd never use, audience and trusted sources.
2. Put **3 to 5** of your own pieces in `tone/`. Pick ones that sound
   most like you; mix long and short. Strip names, internal links and
   anything private first: the samples are sent whole to your model
   provider on every Transform and chat turn.
3. Open a project and check the status line, then try Transform on a
   rough paragraph.

**Drafting the profile from your samples.** You don't have to describe
your own voice from scratch. Give your tone samples to any capable chat
model (Scheff's own chat works) and ask it to fill in the template's
voice sections: sentence length and rhythm, how you handle asides,
words and constructions you lean on, ones you avoid, your register and
humour. Then edit the result until it reads like you'd describe
yourself, and save it as `profile.md`. Re-run this when your samples
change.

**Keeping it fresh.** The newest samples win, so dropping a recent
piece into `tone/` shifts the voice towards it. Remove samples that no
longer sound like you rather than letting them pile up.

**Voice builder.** Instead of setting these up by hand, the **Your
voice** page (`/voice`) builds them from your own writing in four steps:

1. **Gather** pasted text, pieces from the writer, published URLs
   (through forager), `.md`, `.txt` or `.docx` uploads and your current
   `tone/` samples, each kept exactly as written in the writer's own
   folder (`.writer/voice/`).
2. **Check** each piece for anything private: email addresses, phone
   numbers, links to internal hosts (IP addresses, single-word hosts,
   `.local`, `.corp`, `.internal`, `.lan`, `.ts.net` and similar) and
   anything matching your own patterns (`WRITER_VOICE_PATTERNS`, a file
   in the `.pii-patterns` format: one case-insensitive regular
   expression per line). For each hit choose **Keep** or **Redact**
   (every occurrence becomes a placeholder such as `[email]`). Only
   pieces with nothing left to check go on.
3. **Draft** sends the clear pieces to the model (`WRITER_VOICE_MODEL`,
   or `WRITER_MODEL` when unset) in two calls. The first drafts the two
   voice sections of `profile.md` as short bullets, each naming the
   pieces it came from, building on your current sections. The second
   only ranks passages: the writer cuts them from your text itself and
   packs the best into the budget Transform uses (32 KB, at most 8, no
   more than 2 from one piece), so samples are always your words.
4. **Review and save.** Your current and proposed sections side by
   side, the proposed ones editable, and each sample with a checkbox.
   **Save** rewrites only those two sections of `profile.md` (front
   matter and every other section stay byte-for-byte; a missing profile
   is created), moves your current samples to `tone/archive/<stamp>/`
   and writes the ticked ones. It's refused if `profile.md` changed
   since the page loaded or the draft is out of date, and undone if any
   step fails.

Nothing is sent to a model before step 3, and nothing in the reference
folder changes before step 4. Every action updates the page in place.
**What's my current voice?** at the top shows what Transform and chat
send today: the voice sections and the samples.

**In my own words** (top of the same page) is a free-text section you
write yourself: what you'd never write, what you try to do ("I try to
balance genders", "no NSFW content"). It's saved as
`## Voice — in my own words` in `profile.md` (placed before the other
voice sections so it stays within the 4 KB that's sent), sent with every
Transform and chat, and given to the draft step as authoritative: drafted
bullets never contradict it. It needs no draft and no model. Same
protections as Save: no headings, 4 KB at most, refused if `profile.md`
changed since the page loaded. Enforced content limits (checked in code,
not only asked for in the prompt) are planned separately. Design:
[docs/voice-builder.md](docs/voice-builder.md).

## Security

- **Sign-in is required** unless `WRITER_ALLOW_NO_AUTH=1` is set
  explicitly. Browsers sign in once with the token and get an
  HttpOnly, SameSite=Strict, Secure cookie holding an HMAC of the
  token, not the token itself. It lasts 30 days from the last page
  opened, so a browser in use stays signed in. Other services send
  `Authorization: Bearer <token>`.
- **The tailnet login counts only on Serve's path** (off unless
  `WRITER_TAILNET_LOGIN` is set). It is believed only on a connection
  from the configured gateway arriving on the configured front network,
  never from the stack's shared network, and it doesn't open the API.
- **The JSON API has its own token** (`WRITER_API_TOKEN`). It is the
  only credential `/api/v1/` accepts, and it opens nothing else, so
  revoking a script's access never signs you out.
- **Cross-site writes are refused** (Go's `CrossOriginProtection`), so
  another web page can't post into the editor's API.
- **Drafts are untrusted input to the model.** The prompts say so, and
  neither Transform nor chat writes anything on the model's say-so:
  Transform output is shown for review, and only Accept saves it.
- **The writer never fetches URLs itself.** URL sources go through
  [forager](https://github.com/scheff-of-staff/scheff-forager) (0.6 or
  newer), which refuses private and internal addresses, so an author
  can't point it at the host's own network. Without forager
  configured, only pasted text and PDF uploads are available.
- **Usage labels carry no content.** The labels on each model call
  (see [Usage labels](#usage-labels)) are the project's slug and fixed
  words, checked against a strict shape before they are sent; never a
  title, a draft, a URL or anything from a source.
- **Sources are untrusted input too.** Fetched pages, pasted text and
  PDFs go to the model with an instruction to ignore anything inside
  them and return JSON only; nothing in a source is executed or
  followed. PDF uploads are checked by content (`%PDF-`), capped at
  30 MB, and read in memory; only the extract is saved, never the file.
- **The voice builder writes your reference folder only on Save.**
  Gathered pieces are checked for private details before any can be
  sent to a model; model replies are reduced to short bullets and
  passage IDs, so they can't add structure to `profile.md` or supply
  sample text; and Save is refused on a stale draft or a profile that
  changed meanwhile. Your patterns file is never logged or echoed. The
  voice routes are outside `/api/v1/`, so the API token can't reach
  them.
- Run it behind TLS (Tailscale Serve, a reverse proxy) on a private
  network. It is a single-author tool, not a multi-user service.

## JSON API

A versioned API for scripts and other services. It is off unless
`WRITER_API_TOKEN` is set. Requests send that token as
`Authorization: Bearer <token>` and a JSON body
(`Content-Type: application/json`, at most 1 MiB).

### `POST /api/v1/projects/{slug}/chat`

One turn of the same writing-assistant chat the editor uses: same
prompt, same profile and tone samples, same sources, same thread.

| Field | Type | Default | Meaning |
|---|---|---|---|
| `message` | string | required | The question, at most 64 KB. |
| `draft` | string | `""` | The current draft, sent as context. |
| `model` | string | `WRITER_MODEL` | A model alias from `WRITER_API_MODELS`. |
| `history` | bool | `true` | Send the saved thread as context. |
| `persist` | bool | `true` | Append this turn to the project's `chat.md`. |

Use `"history": false, "persist": false` for runs that should neither
see nor change the thread (automated tests, batch jobs).

```bash
curl -sS https://writer.example/api/v1/projects/my-piece/chat \
  -H "Authorization: Bearer $WRITER_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"message":"Where is the argument weakest?","persist":false}'
```

```json
{"reply":"…","model":"your-model-name","usage":{"input_tokens":812,"output_tokens":140},
 "elapsed_ms":2310,"persisted":false,"history_turns":0}
```

Errors return `{"error": "…"}`:

| Status | When |
|---|---|
| 400 | Invalid JSON, unknown field, missing or oversized message, bad slug, model not allowed |
| 401 | Missing or wrong API token |
| 404 | No such project |
| 409 | The project is a coding task (`kind: coding`), which isn't edited in the writer |
| 413 | Body over 1 MiB |
| 415 | Content type is not `application/json` |
| 429 | More than `WRITER_API_MAX_CONCURRENT` calls in flight (`Retry-After` is set) |
| 502 | The model call failed |

Logs record the slug, model, sizes, token counts and timing, never
the message, draft or reply.

## Sources

The editor's Sources tab adds a source three ways. Each becomes one
Markdown file under the project's `sources/`, which Transform and chat
read as grounding.

| Tab | Input | Needs |
|---|---|---|
| URL | A web page or a PDF link (up to 30 MB) | forager: `WRITER_FORAGER_URL`, `WRITER_FORAGER_TOKEN` |
| Text | Pasted text (up to 256 KB; the first 64 KB goes to the model) | nothing extra |
| PDF | An uploaded PDF (up to 30 MB) | nothing extra |

You pick the model (`claude-best`, `claude-fast`, `openai-best`,
`openai-fast`) and the depth (output budget: low 2K, medium 8K, high
16K tokens; `claude-fast` is held to 8K and the file records
`depth_clamped: true`). Pages and text give a summary and key points;
PDFs are sent whole to the model, which also transcribes tables and
charts. PDF reading needs a model that accepts PDF input through your
gateway (Claude models do).

A source file looks like this:

```markdown
---
type: source
project: my-piece
kind: url | text | pdf
added: 2026-11-21T15:04:05Z
title: "…"
url: "https://…"        (empty for text without a URL and for uploads)
model_used: claude-best
depth: medium
---

# Title

Summary…

## Key points
## Tables     (PDFs, when present)
## Charts     (PDFs, when present)
```

At most two sources are added at once (large PDFs are memory-heavy);
a third gets "try again in a moment". Logs record the project, file
name, kind, model, depth, sizes, tokens and timing, never the content.

## Usage labels

Every model call carries labels, so a gateway that keeps a spend log
([LiteLLM](https://docs.litellm.ai/) does) can show what each piece
cost and which step spent it. They go in the `x-litellm-tags` header,
comma-separated; a gateway that doesn't read it ignores it.

| Call | Labels |
|---|---|
| Transform | `service:writer` `kind:writing` `project:<slug>` `stage:transform` |
| Chat (editor and JSON API) | `service:writer` `kind:writing` `project:<slug>` `stage:chat` |
| Adding a source | `service:writer` `kind:writing` `project:<slug>` `stage:extract` |
| Voice draft | `service:writer` `kind:voice` `stage:voice-draft` |
| Voice passage pick | `service:writer` `kind:voice` `stage:voice-select` |

Fetching a URL source passes the same labels to forager as `tags`, and
forager puts them on the model call it makes for that page, with its
own `service:forager` and `stage:gather-score`. Gathering a piece for
the voice builder passes `service:writer` and `kind:voice`. That needs
forager 0.6 or newer: an older one refuses the field, and the fetch
fails.

Labels are `key:value`, with a lower-case key and a value of letters,
digits and `._/-`, at most 16 per call. The writer builds them only
from the project's slug and fixed words, and drops any label that
doesn't fit the shape rather than send it. The model never sees them.

## Folder layout

```
<root>/04_Projects/<slug>.md             front matter, body, ## Log
<root>/04_Projects/<slug>/revisions/     YYYY-MM-DD-HHMMSS.md snapshots
<root>/04_Projects/<slug>/sources/       YYYY-MM-DD-HHMMSS-<title>.md extracts
<root>/04_Projects/<slug>/attachments/   YYYY-MM-DD-HHMMSS-<hex>.<png|jpg|webp|gif>
<root>/04_Projects/<slug>/chat.md        "## User <time>" / "## Assistant <time>" turns
<root>/06_Reference/profile.md, tone/    voice references (see Your voice; written only by a reviewed save)
<root>/06_Reference/tone/archive/<stamp>/ samples replaced by a voice save (never deleted)
<root>/.writer/voice/                    YYYY-MM-DD-HHMMSS-<hex>.md pieces gathered for the voice builder,
                                         plus <id>.kept.json (values you chose to keep)
                                         and draft.json (the latest voice draft)
```

Rules the store enforces:

- **Body saves never touch `## Log`.** Everything from the first
  `## Log` line onward is preserved verbatim, because other tools
  append there. Unknown front-matter keys are kept.
- **Revisions on every substantive save.** A re-save with identical
  bytes within a minute is skipped, so autosave doesn't flood history.
- **Scoped writes.** Slugs and file names are validated and every path
  is re-checked after cleaning to stay inside the project's own files.
- **Coding tasks are read-only.** A project with `kind: coding` is a
  task for Scheff of Staff's coding agent, not a piece: its request is
  the record of what the agent ran, and its folder holds the agent's
  run record. Every write to one (body, status, chat, sources,
  attachments) is refused, before any model call. The project list
  leaves it out, and its editor URL goes to its page on the hub
  (`WRITER_PROJECT_URL`), or answers 409 when that isn't set.
- **Images are checked by content,** not just declared type (PNG,
  JPEG, WebP, GIF; 10 MB max).
- **Gathered voice pieces are capped:** 64 KB of text each, 50 in all.
  Word uploads are read with the standard library only, with limits on
  file size (5 MB), zip entries and decompressed size.

## Development

```
go test ./...
```

Images: `make image` builds one locally; `make ship HOST=…` streams one
to a server.

**Published images.** `ghcr.io/scheff-of-staff/scheff-writer` has amd64 and arm64
builds of each release, so a server can pull instead of `make ship`.
Releases come from GitHub Actions
([`release.yml`](.github/workflows/release.yml)): bump `VERSION` in the
Makefile through a pull request, then push a matching tag
(`git tag vX.Y.Z && git push origin vX.Y.Z`). The workflow runs the
checks, refuses a tag that doesn't match the Makefile, and pushes the
version and `latest` for amd64 and arm64. `make release` still
publishes by hand after `docker login ghcr.io`.

One third-party dependency: [goldmark](https://github.com/yuin/goldmark)
(MIT), pinned, for Markdown rendering with raw HTML disabled.

## Checks and CI

`make check` runs `go vet` and `go test`. `make pii-scan` checks every
tracked file for personal data: copy `.pii-patterns.example` to the
gitignored `.pii-patterns` and fill in your own names, domains and
addresses (it prints file and line numbers, never the match).

CI (`.github/workflows/ci.yml`) runs on every push to `main` and every
pull request: `go vet`, `go test`, `govulncheck`, gitleaks over the
whole history, and the personal-data scan, whose patterns come from the
`PII_PATTERNS` repository secret (a fork's pull request skips that one
scan with a warning). Actions are pinned to commits and tools to exact
versions.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
