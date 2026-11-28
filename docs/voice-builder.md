# Voice builder (design)

Status: **proposed**, not built. Discuss changes on the pull request
that adds this file.

## Why

Transform and chat match the author's voice using two files in the
reference folder (see the README, "Your voice"): `profile.md` and
`tone/*.md`. Setting them up today is manual:

- **Gathering:** writing published on the web, in Word documents or
  already finished in the writer has to be copied, pasted and cleaned by
  hand.
- **Curation:** the writer sends the 8 most recently modified samples,
  so one off-key recent piece pulls the voice.
- **Drafting:** the voice sections of `profile.md` are drafted in a
  separate chat and pasted back. Hand-editing has broken the front
  matter before.
- **Privacy:** samples go to the model provider on every Transform and
  chat turn. Nothing checks them for names, addresses or internal links
  first.

The voice builder is a page in the writer that turns a pile of the
author's own writing into a reviewed voice profile and a curated set of
samples, and saves them only when the author approves.

## Scope

In:

1. **Gather** writing from four places: pasted text, finished pieces
   in the writer, published URLs (fetched by scheff-forager) and
   uploaded files (`.md`, `.txt`, `.docx`).
2. **Flag** anything that looks private in each piece. The author
   clears each flag (keep it or redact it) before the piece can be used.
3. **Draft** the two voice sections of `profile.md` ("Voice —
   sentence-level" and "Voice — what I'd never write") from the
   gathered pieces.
4. **Select** the passages that best show the voice, as verbatim
   excerpts for `tone/`, within the existing 32 KB budget.
5. **Review and save**: a side-by-side view of the current and proposed
   profile sections and samples. Nothing is written to the reference
   folder until the author presses Save.

Out, for now (each reuses the save path built here):

- The **profile editor**: editing the rest of `profile.md` (who I am,
  topics, audience, name, pronouns) through a form.
- **Writer content limits**: topics the author doesn't write about and
  how to treat explicit content, enforced in code. The builder may later
  *suggest* defaults from the same samples.
- PDF uploads (see Open questions).

## How it works

### 1. Gather

Each piece of writing becomes a **candidate** in a staging area in the
writer's own folder (`<root>/.writer/voice/`), not in the reference
folder. A candidate is a Markdown file with front matter: `origin`
(`paste`, `project`, `url`, `upload`), the source title or URL, the
date gathered, and its flag state.

| Source | How | Notes |
|---|---|---|
| Paste | Text box | Up to 64 KB per piece. |
| Writer piece | Pick from the project list | Reads the project's current draft. |
| URL | scheff-forager `POST /gather`, as sources already do | The writer never fetches URLs itself. Readable text only. |
| Upload | `.md`, `.txt`, `.docx` | `.docx` is read with the standard library (`archive/zip` + `encoding/xml`), no new dependency. Caps: 5 MB file, 2 MB uncompressed text, 2,000 zip entries. |

Text is kept **verbatim**. The builder never paraphrases the author's
writing, because a paraphrase is the model's voice, not theirs.

### 2. Flag

A scan runs on every candidate when it is gathered and again after any
edit:

- **Deterministic checks:** email addresses, phone numbers, URLs whose
  host is private or internal (non-public suffix, IP address, intranet
  names), and the operator's own patterns from an optional file
  (`WRITER_VOICE_PATTERNS`, one regular expression per line, same
  format as `.pii-patterns`).
- **Model check (optional):** a model pass lists likely names of people
  and organisations. Its output is only a list of strings that are
  matched back against the text; it can add flags but never edits text.

Each flag shows in context with two actions: **keep** (it's public, or
it's mine) or **redact** (replace with a neutral placeholder). A
candidate with an uncleared flag can't be used in a draft or saved.

### 3. Draft

One model call reads the cleared candidates (within a budget; the
largest pieces are trimmed first) and returns JSON:

- the two voice sections, as Markdown, capped at 2 KB together;
- a short "evidence" note per bullet: which candidate it came from, so
  the author can check the claim.

The prompt treats candidate text as **untrusted data** (a fetched page
may contain instructions). The output is a draft shown to the author,
never written anywhere on its own.

### 4. Select

The builder splits each cleared candidate into passages (paragraph
groups of roughly 600 to 2,000 characters) and gives each an ID. A
second model call returns **only IDs**, ranked by how well each passage
shows the voice, with a one-line reason. The writer then:

- takes passages in ranked order until the 32 KB tone budget is full,
  at most 8 passages and at most 2 from any one piece;
- uses the passage text from its own split, so the model can't alter
  an excerpt.

### 5. Review and save

The review page shows:

- the current and proposed voice sections side by side, editable;
- the proposed samples, each removable, with its source and reason;
- the current `tone/` samples that the new set would replace.

**Save** does, in one operation:

1. Rewrites only the two voice sections of `profile.md`. Front matter
   and every other section are kept byte-for-byte. If `profile.md`
   doesn't exist, it's created from the template's headings.
2. Moves the replaced samples into `tone/archive/<date>/` (the loader
   skips subfolders), so nothing the author wrote is deleted.
3. Writes the new samples as `tone/<date>-<slug>.md` with front matter
   naming their source.

Writes are atomic per file, and the save checks that `profile.md`
hasn't changed since the review page loaded (a stale save is refused,
not merged).

## Security

- **Authority.** Only the signed-in author can save. The `/api/v1/`
  API token cannot reach any voice endpoint. This matches the Scheff
  contract: `06_Reference/` is written only by an explicit operator
  action in a package UI.
- **Untrusted content.** Fetched pages, uploads and pasted text are
  data. Model output is limited to a size-capped draft and a list of
  IDs or strings; nothing it returns is executed, followed or saved
  without review.
- **Uploads.** Extension and magic-byte checks, size caps, zip-bomb
  limits (uncompressed size, entry count, no nested archives), no
  macros or embedded objects read.
- **Paths.** Staging and sample filenames are generated by the writer;
  no user-supplied text becomes a path.
- **Logging.** Metadata only (counts, sizes, durations, status). No
  candidate text, flags or drafts in logs.
- **Provider exposure.** The page says plainly that cleared samples are
  sent to the configured model on every Transform and chat turn.

## Testing

Written before the code:

- **Store:** staging round-trip; voice-section rewrite keeps front
  matter and other sections byte-for-byte; missing `profile.md`;
  archive-then-write; stale-save refusal; generated names only.
- **Upload:** `.docx` text extraction (headings, lists, line breaks);
  rejects a renamed binary, oversize, too many entries, a nested zip and
  a zip bomb.
- **Flags:** each deterministic check, operator patterns, keep and
  redact, an uncleared flag blocks use.
- **Select:** budget packing, the per-piece cap, unknown IDs ignored,
  excerpt text comes from the writer's split, not the model.
- **Web:** auth required, API token refused, CSRF/SameSite behaviour
  matches the existing forms.

## Build order

Each step is its own pull request:

1. **V1a, gather:** staging store, paste, writer pieces, URL, upload.
2. **V1b, flag:** deterministic scan, operator patterns, keep/redact.
3. **V1c, draft and select:** the two model calls and the packing.
4. **V1d, review and save:** the review page, section rewrite, archive.
5. **Docs:** README "Your voice", and the profile template note in
   scheff-of-staff ("the LLM never writes here" becomes "drafted with
   your approval").

## Open questions

- **PDF uploads.** forager returns PDF bytes, and the writer already
  sends PDFs to the model for source extracts. A model transcription
  isn't guaranteed verbatim, which matters for voice. Options: leave
  PDFs out, accept them marked "transcribed", or add a text-extraction
  step to forager (already on its backlog).
- **Re-running.** When the author adds new writing later, should the
  builder start from the current samples and propose changes, or start
  fresh each time?
- **Model choice.** The draft and select calls may deserve a stronger
  model than Transform. A separate `WRITER_VOICE_MODEL` setting, or
  reuse `WRITER_MODEL`?
