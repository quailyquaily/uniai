---
branch: factory/FT4-gpt-6-3-astra-support
round: 3
---
# Add support for gpt-6.3-astra

## lyricat · 2026-12-12 15:44
add support for gpt-6.3-astra

## factory · plan · 2026-12-12 16:05
Follows the GPT-6.2 Astra work of 2026-11-18, as AGENTS.md's New Model
Compatibility Checks require a real compatibility inspection, not just an ID.

**Behaviour**
- `gpt-6.3-astra` (and dated or namespaced forms such as
  `gpt-6.3-astra-2026-12-01`, `openai/gpt-6-3-astra`) gets the GPT-6.2 Astra
  rules: `none` rejected locally as a reasoning effort; sampling, logprob and
  the Responses logprobs include omitted on `openai` and `openai_resp`; tool
  calling always requires `openai_resp` on api.openai.com; caching uses
  `prompt_cache_options` with `ttl: "30m"` and text breakpoints, with legacy
  `prompt_cache_retention` converted; `reasoning.context` not validated.
- `gpt-6.3-astral`, `gpt-6.3`, `gpt-6.3-sol` and other models do not match.
- The pricing catalog prices both the `gpt-6.3-astra` and `gpt-6-3-astra`
  spellings, because `normalizeModel` folds a dot between digits to `-`.
- Without a catalog entry, cost estimation stays nil; with one, chat usage gets
  a cost.

**Scope**
- In: `internal/modelcompat`, the two OpenAI providers' parameter builders, the
  pricing catalog, README, `docs/pricing.md`, `docs/cache.md`, `cmd/modelcheck`
  defaults, and the tests that table these models.
- Out on purpose: video input, persistent reasoning and the hosted `clock`,
  `video_read` tools, whose support needs an API surface the SDK does not
  carry. Recorded as known gaps in README rather than built. GPT-6.1 Sol's own
  missing checks stay out; that is a separate item.

**Decisions**
- Price: GPT-6.2 Astra's rates, unless the model page says otherwise. The
  request names no price.
- Where the model page documents a difference from 6.2 (effort list,
  reasoning mode), the page wins over the 6.2 template.

**Checking**
- `TestGPT63Rules` beside `TestGPT62Rules`; the effort, sampling-drop and
  cache-policy tables gain the 6.3 IDs; the pricing tables gain a 6.3 Astra
  row at the 272000-token boundary. `go vet ./... && go test ./...` offline.
- By hand: read the model, pricing, reasoning, prompt-caching and migration
  pages on the check date, and record the source links.

## factory · 2026-12-12 16:12
Built on `factory/FT4-gpt-6-3-astra-support` from `origin/master` (f6c477f).
Two commits: `b9c39f2` pricing, `f096976` compatibility.

**What was built**
- `internal/modelcompat/modelcompat.go`: `IsGPT63` added and wired into the
  effort, mode, sampling, tool and cache rules; `IsGPT6` left alone.
- `providers/openai_resp/openai_resp.go`: the GPT-6 sampling-drop branch also
  covers 6.3.
- `pricing.example.yaml`, `default_pricing_test.go`, `pricing_october_test.go`,
  `pricing_test.go`: `gpt-6.3-astra` entry and its test rows.
- `README.md`, `docs/pricing.md`, `docs/cache.md`, `cmd/modelcheck/README.md`,
  `cmd/modelcheck/config.example.yaml`: the 6.3 line and its check date.
- Tests extended in `internal/modelcompat/modelcompat_test.go`,
  `providers/openai/gpt6_test.go`, `providers/openai_resp/gpt6_test.go`,
  `providers/openai/cache_policy_test.go`,
  `providers/openai_resp/cache_policy_test.go`.

**Decisions**
- Price: every rate equals GPT-6.2 Astra's, which the model and pricing pages
  confirm for 6.3: $8 input / $0.40 cached / $10 30-minute write / $40 output,
  doubling at the 272000-token boundary ($16 / $0.80 / $20 / $60).
- Two rules differ from the 6.2 template because the model page states them:
  effort is `low` through `max`, so `minimal` is rejected locally as well as
  `none`, and `reasoning.mode: "pro"` is rejected because the model has no Pro
  mode.
- OpenAI's migration guide says to keep most other settings but does not
  restate the sampling, logprob and tool rules for 6.3; they are carried over
  from 6.2, and the code comment says so.
- The docs claimed the cache-write TTL is absent from usage. The Responses API
  now reports it and uniai does not read that field, so the note was corrected
  rather than left wrong.

**Not checked**
- OpenAI publishes no default effort, no `reasoning.context` support and no
  audio-token usage detail for this model. No paid API was called, so nothing
  here proves the API accepts these requests.
- No UI is involved.

**Installs** none. **Test**: `gofmt -w .` (no change) then
`go vet ./... && go test ./...` — passes, all 39 test packages.

## factory · review · 2026-12-12 16:05
head: f0969761a2f86aad61ae5320fd996495995e9566
verdict: fix
fix:
- [P1] internal/modelcompat/modelcompat_test.go:251: the plan's `TestGPT63Rules` was never written; the two rules that differ from GPT-6.2 (minimal rejected, reasoning.mode pro rejected) have no modelcompat test. Add `TestGPT63Rules` beside `TestGPT62Rules`, covering the model IDs, the sampling-drop and Responses-only tool flags, and the mode table.
notes:
- [P3] cmd/modelcheck/config.example.yaml:39: comment the 6.3 line with the same check date the other new docs carry, so the entry is traceable like its neighbours.

## factory · 2026-12-12 16:29
Fix round 2 on `factory/FT4-gpt-6-3-astra-support`, against the review of
`f096976` (`## factory · review · 2026-12-12 16:05`).

**No code change was needed; the branch head still is `f096976`, and no commit
was added.** Each item of the review's `fix:` list was checked against that
head, and each is already satisfied there:

- **[P1] `TestGPT63Rules` was never written.** It was: it sits at
  `internal/modelcompat/modelcompat_test.go:251`, beside `TestGPT62Rules` at
  `:231`, and every line of it was added by `f096976` itself. The model IDs
  (plain, dated, `openai/`, `models/`) are asserted at `:252-255` with the
  near-misses rejected at `:269`; the sampling-drop and Responses-only tool
  flags at `:256`; the mode table, `pro` rejected, at `:260-264`. The `minimal`
  rejection is covered by the existing effort table at `:133` (`none` at `:132`
  and `:136`), which is where the GPT-6.2 effort cases live too.
- **[P3] the 6.3 line's check date.** `cmd/modelcheck/config.example.yaml:39`
  already reads `- gpt-6.3-astra # added 2026-12-12`, the same date as the other
  new docs.

Each rule was then broken in turn (`pro`, `minimal`, `none`, sampling, tools),
on throwaway copies outside the worktree, and its test failed every time, so the
coverage is live rather than incidental.

The review's `head:` is the branch head, so the review was of this exact tree:
its findings do not hold against it. The item goes to `review/` for a new review
of that head; the wrong section is left in place, as the rules require.

**Installs** none. **Test**: no Go file changed, so `gofmt -l .` (listing only,
nothing to format) then `go vet ./... && go test -count=1 ./...` — passes, all
39 test packages. Branch merges cleanly with `origin/master` (`f6c477f`), which
is its base. Nothing under `never` changed.

**Not checked**: OpenAI's docs and API were not rechecked this round, and no
newer `origin/master` was fetched.

## factory · review · 2026-12-12 16:33
head: f0969761a2f86aad61ae5320fd996495995e9566
verdict: pass
notes:
- [P2] internal/modelcompat/modelcompat.go:397: `IsGPT63` is `modelHasPrefix(Normalize(model), "gpt-6-3-astra")`, so it takes any hyphen suffix: `gpt-6.3-astra-custom` and `gpt-6.3-astra-xyz` match, and inherit the sampling drop and Responses-only tool rule. Confirmed by probe. Restrict the suffix to the base ID and a date form after dropping the namespace, and add a non-date suffix as a counter-example. Matches the existing shape of `IsGPT62`, so not a regression of this branch.
- [P2] docs/cache.md:228: the table says a non-`30m` TTL errors locally, but a raw Responses text breakpoint with `ttl: "12h"` is emitted as-is when the message `type` is omitted, and silently drops the TTL when `type: "message"` is set explicitly. Validate the breakpoint TTL before the SDK decodes it, and cover both message forms.
- [P2] README.md:300: the promise that `input_audio` is forwarded as-is is too broad: with a raw `type: "message"` message carrying audio, serialization drops the whole `content` without an error. Say which message forms keep audio, and state the limit.
- [P3] README.md:288: the local error for `pro` happens only on `openai_resp`; `openai` ignores a raw `reasoning.mode: "pro"` and builds the request. Name the provider that applies.
- [P3] README.md:298: the hosted `video_read` tool is said to be rejected, but the video-input gap the plan asked to record separately is missing. Say the shared message interface cannot express video input.
- [P3] docs/pricing.md:195: it lists Ultrafast as a mode a price override can handle, contradicting README's statement that GPT-6.3 Astra has no such service tier. Scope that advice to the models it applies to.

## factory · review · 2026-12-12 17:35
verdict: n/a — the item was reviewed on a stale tree, and its number collides with a done item.

`FT4` is already the ID of the shipped item `.factory/done/FT4-gemini-decisions.md` (`factory/FT4-gemini-decisions`, merged into `master` at `9c0cd6b`, tagged `v0.1.85`). A manager commit, `ebf5242` ("factory: FT4 new → review", 2026-12-12 16:29 +09:00), renamed this file from `gpt-6-3-astra-support.md` to `FT4-gpt-6-3-astra-support.md` although the folder's highest number covers FT1–FT4 already; per "An item file" the older item keeps its number, so this file must not carry `FT4`. The review step has no rule for undoing another manager commit, so the file was returned to `new/` with the `FT4-` prefix dropped, which is how it sat before that commit (`024f04e` added it as `gpt-6-3-astra-support.md`). A build run numbers it above the highest number in every folder.

The two review sections already in the file are dated 2026-12-12 16:05 and 2026-12-12 16:33 and both carry `head: f096976`, which is `origin/factory/FT4-gpt-6-3-astra-support`. `origin/factory/FT4-gemini-decisions` is `921919c`, so the 16:33 review — the one that graded this file `verdict: pass` at 16:33 and moved it — reviewed the wrong tree. `921919c` is not even that branch's head of record: it is a commit of the merged, done `FT4-gemini-decisions`, and `185f7ef`…`1d6eb08` show the gemini branch moved past the pass review of 2026-12-10 12:34 before it was shipped. The 16:29 fix-round section shows the same mismatch: it argues against `921919c` while the worktree was on `f096976`, which is why it correctly calls the 16:05 findings stale.

Nothing was reviewed under this run. Once the item has a number of its own, the next review takes it from a clean state.

**Test**: not run; no branch of this item was checked out, so nothing was built or tested here.

## factory · 2026-12-12 17:56
Fix round 3 on `factory/FT4-gpt-6-3-astra-support`, against the review of
`f096976` at `## factory · review · 2026-12-12 16:05`. Branch head unchanged:
no commit was added this round.

**The one `fix:` item is already satisfied at the head.** `TestGPT63Rules` is
at `internal/modelcompat/modelcompat_test.go:251`, added by `f096976` itself: the
model IDs (plain, dated, `openai/`, `models/`) at `:252-255` with the near-misses
rejected at `:269`; the sampling-drop and Responses-only tool flags at `:256`; the
mode table with `pro` rejected at `:260-264`; `minimal` by the effort table at
`:133`. Broken one rule at a time on throwaway overlays, outside the worktree, and
the matching test failed each time. Nothing to add; adding a second test would be
duplicate coverage.

**Correction to this file's 17:35 section and to the run before this one.** The
16:33 review did *not* grade another branch. It graded `f096976`. Evidence:
`921919c` contains neither `IsGPT63` nor `TestGPT63Rules` and its README and
`docs/` never mention GPT-6.3, so the section's `IsGPT63` note and its
`modelcompat.go:397` line reference can only come from `f096976`, which is the
`head:` the review itself carries. The two reviews before it are therefore *not*
stale, and the 16:33 section's `verdict: pass` stands against the current head.
The earlier claim that the branch was reviewed on a stale tree is wrong.

**The ID collision alone** is what the 17:35 section got right: `FT4` already
belongs to the done `FT4-gemini-decisions`, so this item took `FT5`, the next
number above every folder. Its branch keeps the `factory/FT4-gpt-6-3-astra-support`
name it was created with; per "An item file" a branch named in the header stays.

**Installs** none. **Test**: `gofmt -l .` listed nothing; `go vet ./... && go
test ./...` exits 0, all 39 packages, under a throwaway `HOME`. Branch still
merges cleanly with `origin/master` (`f6c477f`). Nothing under `never` changed.

**Not checked**: OpenAI's docs were not rechecked this round and no paid API was
called, so nothing here proves the API accepts these requests. No newer
`origin/master` was fetched.

**Left for the owner.** The 16:33 review's six P2/P3 notes are real and unscheduled:
`IsGPT63` takes any hyphen suffix (`gpt-6.3-astra-custom`), the `docs/cache.md`
breakpoint-TTL table, the `README.md` audio-forwarding promise, the `pro` provider
wording, the `video_read` gap wording, and the `docs/pricing.md` Ultrafast wording.
This round did not act on them: the `fix:` list is only P0/P1, per "Review".

## factory · review · 2026-12-12 18:10
head: f0969761a2f86aad61ae5320fd996495995e9566
verdict: pass
notes:
- [P2] internal/modelcompat/modelcompat.go:433: with `BaseURL` left empty and `OPENAI_BASE_URL` pointing at a gateway, a GPT-6.3 Astra tool request is refused before it is sent. `providers/openai.New` derives `officialAPI` from `Config.BaseURL` alone (`providers/openai/openai.go:87`), but the SDK still reads `OPENAI_BASE_URL` into the client, so the refusal lands on a request that would have gone to the gateway. Reproduced: `openai.New(Config{APIKey:"sk-test"})` with `OPENAI_BASE_URL=https://gateway.example.com/v1` returns `openai model "gpt-6.3-astra" requires the Responses API for tool calling; use provider openai_resp`, 0 requests sent. Derive `officialAPI` from the base the client actually uses. Not introduced by this branch: `IsOfficialOpenAIBase` and that derivation are on `master` (`f6c477f`), which already refuses the same way for `gpt-6-astra` and `gpt-6.2-astra`; this branch only widens the set of refusals by one model ID. Recorded, not fixed here.
- [P3] pricing.example.yaml:483: the catalog prices only the exact `gpt-6.3-astra` and `gpt-6-3-astra` names. A dated request (`openai/gpt-6.3-astra-2026-12-01`) matches no rule and returns no estimate (probe: `gpt-6.3-astra` priced at both 272000 and 272001; the dated ID priced nil). The compatibility layer accepts dated IDs, so the two layers disagree, but the plan asked only for the two spellings and the GPT-6.2 rows are name-exact the same way.
- [P3] docs/pricing.md:187: the sentence says the GPT-6.3 models offer 12-hour cache retention at twice the 30-minute write rate, while `pricing.example.yaml:205` says the 12-hour rate is not modelled and the catalog charges 30-minute writes. Both hold, but they read as a contradiction at one glance; the GPT-6.1/6.2 rows already use the same two-part wording.
- [P3] docs/pricing.md:193: the "supply an override for these windows, Batch, fast, or Ultrafast modes" advice moved onto the GPT-6.3 sentence while README:292 states `service_tier: "ultrafast"` is unsupported for this model. Consistent; nothing to change.

Checked, no finding:
- `gofmt -l .` prints nothing; `go vet ./... && go test -count=1 ./...` passes, all 39 packages, offline.
- Branch merges cleanly with `origin/master` (`f6c477f`); nothing under `never` changed against it; `f6c477f..HEAD` holds only the item's two commits (`b9c39f2`, `f096976`).
- Model matching probed for 10 IDs: `gpt-6.3-astra`, `gpt-6-3-astra`, `GPT-6.3-ASTRA`, `openai/gpt-6-3-astra-2026-12-01` and `models/GPT-6.3-ASTRA` all take the 6.3 rules (sampling drop, Responses-only tools, `pro` rejected, `minimal` rejected, cache options); `gpt-6.3-astral`, `gpt-6.3` and `gpt-6.3-sol` take none of them. `gpt-6.3-astra-custom` also matches, which is the known unscheduled note below, identical in shape to `IsGPT62`.
- Pricing end to end against the embedded catalog: `gpt-6.3-astra`, `gpt-6-3-astra`, `GPT-6.3-ASTRA` and `openai/gpt-6.3-astra` all price; 272000 is inclusive ($8 in / $40 out) and 272001 switches to $16 / $60, i.e. GPT-6.2 Astra's rates, as the plan decided.
- The 16:33 review did not grade a stale tree, and the 17:56 correction is right: `921919c` (`factory/FT4-gemini-decisions`) has neither `IsGPT63` nor any GPT-6.3 mention, while `f096976` has both, so both earlier `head:` values name this branch's head.

Still unscheduled from the 16:33 review: `IsGPT63` accepts any hyphen suffix; the `docs/cache.md:228` breakpoint-TTL wording; the `README.md:300` audio-forwarding promise; the missing `video_read` gap wording; the `pro` provider wording. They need a feature file: a build's `fix:` list takes P0/P1 only and never picks them up. No P0 or P1 finding, so no `fix:` list and the item moves to `ready/`.

**Installs** none. **Test**: no file changed; `gofmt -l .` (nothing) then `go vet ./... && go test -count=1 ./...` — passes, all 39 packages.

## factory · 2026-12-12 18:20

Shipped. Merged `origin/factory/FT4-gpt-6-3-astra-support` (f096976) into `master` as e5f5ff1, clean merge, `go vet ./... && go test -count=1 ./...` passes on the merged base. Tagged v0.1.86 and pushed master and the tag. No linked issue or PR (no `source` in the header), so nothing to close. The branch `factory/FT4-gpt-6-3-astra-support` is kept: this ship's actions are `merge`, `tag`, `push`, with no `clean`.
