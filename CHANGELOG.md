# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

While the module is at `v0`, breaking changes ship in minor releases. Read the
**Breaking** section before upgrading.

## [Unreleased]

### Breaking

- **IMAP and POP3 refuse to send a password without TLS.** They used to log in
  in clear text when the server did not offer STARTTLS (IMAP) or when `SSL` was
  false (POP3), so anyone on the network path could read the password; for IMAP,
  stripping STARTTLS from the server's reply was enough. The operation now fails
  with an error that wraps `gsmail.ErrInsecureAuth`, and is not retried.

  **Who this affects.** Receivers created with `ssl` set to false for a remote
  server without TLS. Enable SSL, or, for a server you trust, set
  `receiver.AllowInsecureAuth = true`. `localhost`, `127.0.0.1` and `::1` are
  exempt, as they are for SMTP.

### Added

- **`WithReply` hands back what the mail service answered.** A `Send` whose
  context comes from `gsmail.WithReply(ctx, &reply)` fills in the HTTP status
  and body, or the SMTP reply code and text with its queue id, for an accepted
  and a refused message alike, and the service's own message id when it gave
  one. All five senders support it. A send without it
  reads and allocates nothing extra. `RecordReply` and `RecordHTTPReply` are
  for senders written outside this module.

### Fixed

- `outlook.ToOutlookHTML` no longer mistakes a `<header>` element for `<head>`.
  It used to put the Outlook `<meta>` and `<style>` block inside `<header>` and
  skip the document or table wrapper. It now also recognises `<html>`, `<head>`
  and `<body>` in any letter case (`<Head>`), not only all lower or all upper.
- `outlook.ToOutlookHTML` no longer panics when the HTML has a `<head>` tag
  before the `<html>` tag (for example `<head></head><html><body>…`). It now
  adds the Outlook head block after `<html>` as it does for a document with no
  `<head>`. `Email.SetHTMLBody` runs user HTML through this function, so one
  badly ordered email could crash the sender. A new fuzz test,
  `FuzzToOutlookHTML`, checks that no input makes it panic.
- SMTP, IMAP and POP3 now honour the caller's context for the whole
  conversation, not just the TCP dial. A server that accepted the connection
  and then went silent (no greeting, or no reply after `DATA`) used to block
  `Send`, `Ping`, `Receive` and friends forever, whatever the context said.
  SMTP and POP3 also give up after 10 minutes of server silence on any single
  read or write (RFC 5321 section 4.5.3.2), which bounds pooled SMTP
  connections and their health checks too.
- POP3 refuses a single message larger than 256 MiB instead of buffering it
  without limit, so a hostile or broken server cannot exhaust memory.
- IMAP always closes the socket after an operation. go-imap leaves it open when
  `LOGOUT` cannot be sent, which leaked a file descriptor per failed session.
- Builds of this module use Go 1.27.5 (`toolchain` directive) and
  OpenTelemetry v1.47.0, clearing the 18 advisories govulncheck reported
  against Go 1.27.1's standard library and otel/trace v1.46.0. The `go`
  directive is unchanged, so consumers are not forced onto a newer Go; build
  with 1.27.5 or later to get the standard-library fixes.
- IMAP `Receive` compares the message count and `limit` without truncating
  `limit` to 32 bits.

### Changed

- Message rendering sizes its buffer once and base64-encodes bodies and
  attachments straight into it, and bare `user@domain` addresses skip the
  `net/mail` parser. A 4 KB message drops from 44 to 27 allocations and from
  2008 to 568 bytes; a 256 KB body renders about 4x faster with 81% less
  memory. The output is byte-for-byte unchanged.

- `SignDKIM` signs the message where it already sits in memory instead of
  copying it through `dkim.Sign`, and builds the signed output once at its final
  size. Signing a 100 KB message now allocates 347 KB instead of 454 KB
  (`BenchmarkSignDKIM100KB`). The output is unchanged: the `DKIM-Signature`
  header followed by the original message.

## [v0.11.0]

### Breaking

- **Nine package-level convenience functions are removed:** `Receive`,
  `Search`, `Idle`, `Validate`, `CheckMX`, `CheckSPF`, `CheckDMARC`,
  `CheckDKIM` and `CheckDKIMKey`.

  The root package exposed a facade — a package-level function beside the
  method it delegates to, so `gsmail.Send(ctx, sender, email)` reads as well as
  `sender.Send(ctx, email)`. That is a deliberate shape and it stays. What was
  not deliberate is how far it went: twelve functions existed, three were
  taught anywhere, and the other nine were there for symmetry. `v1` would have
  frozen all twelve.

  **Who this affects.** `Send`, `Ping` and `CheckDomainHealth` — every
  package-level call the README or package documentation shows — are
  unchanged. A caller using one of the nine has a direct replacement and no
  loss of capability:

  ```go
  gsmail.Receive(ctx, r, limit)   →  r.Receive(ctx, limit)
  gsmail.Search(ctx, r, opts, n)  →  r.Search(ctx, opts, n)
  gsmail.Idle(ctx, r)             →  r.Idle(ctx)
  gsmail.CheckSPF(ctx, domain)    →  gsmail.HealthChecker{}.CheckSPF(ctx, domain)
  ```

  Two are worth calling out because they were not pure delegation. `Idle`
  returned a pair of closed channels carrying an error when handed a nil
  receiver; a caller relying on that now needs its own nil check. `Validate`
  type-asserted its argument to `AddressValidator` and reported an error when
  the assertion failed — `AddressValidator` is exported, so the assertion moves
  to the caller rather than disappearing.

  The root package goes from 229 exported symbols to 220, recorded in
  `docs/surface-budget.txt`.

## [v0.10.0]

### Breaking

- **`ParseEmailAddress("")` returns `ErrEmptyAddress` instead of `(nil, nil)`.**

  A nil result with a nil error reads as success, so the idiomatic

  ```go
  a, err := ParseEmailAddress(s)
  if err != nil { return err }
  use(a.Address)
  ```

  dereferenced nil whenever `s` was empty, and nothing in the signature warned
  anyone. Every call site inside this module already wrote
  `err == nil && a != nil` to stay upright — five of them — which is the
  signature admitting the problem rather than five careless callers.

  A nil address now always comes with a non-nil error, and that is the contract
  a test pins across the input space rather than for the empty string alone.

  **Who this affects.** Only a caller that relied on `(nil, nil)` to mean "no
  address, no problem" and branched on the nil rather than the error. A caller
  already checking `err` gets an error where it previously got a panic. Nothing
  inside this module changes behaviour: every internal caller skips on
  `a == nil` and on `err != nil` alike. `NormalizeAddress("")` still returns
  `""`, and `FormatAddress("")` still returns `""`.

### Changed

- **The minimum Go version is now 1.27.1**, up from 1.25.12.

  Go supports the two most recent major releases. With 1.27 out, the 1.25
  series is end-of-life: the seven standard-library advisories the scanner
  was reporting against the old floor are fixed in go1.25.13, but nothing
  after that will be, so a 1.25 floor drifts back to red and stays there.

  The floor is also what the linters run on. CI resolves every job's
  toolchain from this directive with `GOTOOLCHAIN=local`, and both
  `staticcheck` (v0.8.1) and `golang.org/x/vuln` (v1.8.0) now require Go
  1.26 or newer. On a 1.25 floor neither tool would install, so both jobs
  failed before they analyzed a single line — the failure looked like a
  finding and was really a toolchain floor.

- Dependency updates: the AWS SDK (`aws-sdk-go-v2` 1.43.4 → 1.47.0, `config`
  1.32.35 → 1.33.5, `credentials` 1.19.34 → 1.20.5, `s3` 1.106.5 → 1.113.1,
  `sesv2` 1.66.4 → 1.74.0) and OpenTelemetry 1.45.0 → 1.46.0.

## [v0.9.1]

### Fixed

- **`CheckDKIMKey` told an absent `p=` tag apart from an empty one.**
  `dkimPublishedKey` returned a bare string, so a record carrying no `p=` and a
  record carrying `p=` with nothing after it arrived at the check as the same
  empty string. Both reported "DKIM record has no p= tag", which is true of
  only one of them.

  They are different faults with different fixes. An absent tag is a malformed
  record. An empty one is a revocation — the documented way to retire a key —
  and the remedy is to publish a key again, not to go looking for a syntax
  error in a record that has none.

- **The published key is compared with quoting stripped**, alongside the
  whitespace already removed. A TXT record longer than 255 bytes is split into
  several character-strings, and a record read back from a zone file or `dig`
  output keeps the quotes that delimit them. They frame the value; they are not
  part of it.

  **This changes a verdict, not just a message.** A selector whose record was
  read back quoted reported a mismatch and now reports a match. The new answer
  is the correct one — the key was always the right key — but a dashboard
  tracking that check will move, and it will move on records nobody edited.

## [v0.9.0]

### Breaking

- **Trace headers set through `Email.Headers` are no longer rendered.**
  `Received`, `Return-Path`, `Delivered-To`, `DKIM-Signature`,
  `Authentication-Results` and the ARC set are dropped by `BuildMessage` and
  `CustomHeaders`. A caller who set one by hand and expected it on the wire
  loses it silently. See "Changed" below for why.

- **`providertest` reads an empty `Sent` field as a dropped value.** It used to
  treat the zero value as "this transport cannot express that" and skip the
  check. A provider that was quietly dropping Cc, Bcc, a body or an attachment
  disposition passed the suite; it now fails. If the API genuinely has no
  equivalent, name the field in `Harness.Unsupported`.

  All five in-tree providers pass unchanged, so this is only a break for
  out-of-tree implementations — and only for the ones it is about.

### Added

- **`providertest.Harness.Unsupported`**, with the `Field*` constants naming
  what may go in it. The zero-value convention it replaces was invisible in
  both directions: a suite that skipped a check looked exactly like a suite
  that ran it, and a provider dropping a field looked exactly like an API
  without one.

  It sits on `Harness` rather than `Sent` because it describes the transport,
  not one request — SES picks its content shape per message and its `Decode`
  has two return paths, so on `Sent` the list would have to be repeated on
  both, and the branch that forgot would look like a provider dropping fields.

  An unrecognised name is rejected rather than ignored: a string that matches
  nothing disables no check and skips no check while looking deliberate, which
  is the original failure in better clothes.

- **`CheckDKIMKey`** verifies that the DKIM record published for a selector
  carries the public half of the key you actually sign with, and
  **`DKIMPublicKeyRecord`** derives the record a private key should publish.

  `CheckDKIM` only answers "is a well-formed record published?", which is a
  weaker question than it looks: a record can be perfectly valid and belong to
  a key retired months ago. Every message is then signed with a key nobody
  publishes and every receiver records a DKIM failure — worse than not signing
  at all, and invisible until a deliverability report arrives. This is the
  check that catches a rotation applied in one place and not the other.

- **`CheckMX`**, matching the `CheckSPF`, `CheckDMARC` and `CheckDKIM` pair of
  method and package function. The MX lookup was inline in
  `CheckDomainHealth` and could not be called on its own.

- **`ParseRawEmail` now retains the headers `Email` does not model.** It kept
  only From, To, Cc, Subject and Reply-To, so an inbound message lost its
  `Message-ID`, `In-Reply-To`, `References` and every `X-*` field — and
  anything that needed one had to re-parse the raw bytes this package had just
  handed over.

- **`Email.Header`**, a case-insensitive lookup. `net/mail` canonicalises
  `Message-ID` to `Message-Id` and `DKIM-Signature` to `Dkim-Signature`, so
  indexing `Headers` with the expected spelling silently finds nothing. This
  reads a parsed message and one you built alike.

- **`Email.MessageIdentity`** returns a stable identifier and the source it
  came from: `Message-ID`, then mailbox and UID, then a content digest, in
  decreasing order of how widely each holds. The source is returned rather
  than folded into the string because the three kinds of value can collide, so
  a store mixing them should record which was used. Scoping by tenant or
  account stays with the caller. A `Message-ID` is chosen by the sender, so
  deduplicating on it is fine and treating two messages as "the same" for
  anything security-sensitive is not.

- **`Email.MessageID`** returns the value with its angle brackets removed.

### Changed

- **Trace headers are retained but never rendered.** `Received`,
  `Return-Path`, `DKIM-Signature`, `Authentication-Results` and the ARC set
  survive a parse so an inbound message can be inspected, and are dropped on
  render by both `BuildMessage` and `CustomHeaders`: a new message claiming a
  delivery chain or a signature it did not earn is forging its own provenance.
  `In-Reply-To` and `References` do survive, since a reply should carry them.

### Fixed

- **A nonexistent domain reported an error from the MX check** while SPF and
  DMARC reported "not found" for the same domain. One unconfigured domain
  therefore produced two "not configured" verdicts and one failure, which
  reads as an outage rather than as a domain nobody has set up. MX now uses
  the same `isNotFound` treatment as its siblings; a genuine resolver failure
  is still an error.

- Removed `outlookNamespaces`, left behind when the namespace injection moved
  to a per-namespace table to make conversion idempotent. staticcheck flags it
  as unused, so CI would have failed on the next run.

## [v0.8.5]

Recorded after the fact: the tag was cut without a changelog entry.

### Fixed

- **`outlook.ToOutlookHTML` declared `xmlns:v` and `xmlns:o` twice.** They were
  appended to `<html>` unconditionally, so a document that already declared
  them — as any generator emitting VML must — came out with each duplicated.
  Duplicate attributes are invalid; parsers keep the first and discard the
  rest, which is why it went unnoticed.

- **`outlook.ToOutlookHTML` is idempotent.** A second pass re-appended the head
  tags, the mso block, the container table and the body holder, growing a 3.5 KB
  document to 6.7 KB and further on each pass. A pipeline that hardened at more
  than one point therefore shipped a message far larger than it needed to be,
  which matters because Gmail clips at 102 KB and drops everything after the cut.

### Added

- **`outlook.AlreadyConverted`**, so a caller can ask whether a document has
  been through the conversion rather than guess.

## [v0.8.4]

### Fixed

- **The IMAP shutdown test raced the timeout it was measuring.** It gave
  shutdown ten seconds; `idleShutdownTimeout` is also ten seconds, so whenever
  `endIdle` had to wait out its full budget — the case the test exists to
  cover — the shutdown finished at the moment the test gave up. A slow but
  correct shutdown was indistinguishable from a hung one. The budget is now
  derived from the same constant so the two cannot drift apart.

  Dependabot surfaced this on its first day, failing a `go-pop3` bump on a test
  in the `imap` package. The bump was innocent: the `go.sum` diff touched only
  `go-pop3`, so it could not reach `go-imap`. The runner was simply slow enough
  to expose a flake that was already there.

- `attribute.Value.Emit` is deprecated in newer OpenTelemetry releases;
  replaced with `AsInterface`, which exists either side of the bump.

### Changed

- Dependency updates: the AWS SDK (`aws-sdk-go-v2` 1.41.5 → 1.43.4, `s3`
  1.97.3 → 1.106.5, `sesv2` 1.59.0 → 1.66.4 and related), OpenTelemetry,
  `go-pop3` 1.0.0 → 1.0.2, and the GitHub Actions used by CI.

## [v0.8.3]

Tests and documentation. No production code changed.

### Fixed

- **The DKIM signature was never actually verified.** The test called
  `dkim.Verify`, swallowed the error into an empty block, discarded the result
  and left its one real assertion commented out — so it asserted only that the
  string `DKIM-Signature:` appeared. A structurally plausible but
  cryptographically wrong signature would have passed.

  That matters more than an unsigned message would: receivers treat a failed
  signature as a stronger negative than no signature, and the failure is
  silent. `dkim.VerifyOptions` exposes a `LookupTXT` hook, so the whole thing
  verifies offline against a published key — there was never a reason not to.

  Twelve tests now run a real verifier over signed output, covering both
  canonicalisations, multipart messages, Unicode bodies and header coverage,
  with negative controls proving that tampering is detected and a wrong key is
  rejected. **The signing was correct**; it is now proven rather than assumed.

- **The README documented removed APIs.** `ValidateEmailExistence` and the
  `gsmail.MSO*` aliases went in v0.8.0, so anyone copying from the README got
  code that did not compile. All 41 exported symbols the README references now
  resolve, and the benchmark table no longer quotes an unexported function.

### Added

- `SECURITY.md`, stating how to report a vulnerability privately and — more
  usefully — what the library does and does not defend against, so a report
  can be judged against a stated boundary.
- `.github/dependabot.yml`. Ten CVEs were found by hand in one review;
  govulncheck catches the reachable ones per push, but nothing was keeping
  dependencies current between reviews.

## [v0.8.2]

### Added

- **`Email.Envelope`**, separating who a message is *delivered* to from who it
  appears to be addressed to.

  The recipient list was always derived as To + Cc + Bcc, which conflates the
  RFC 5321 envelope — the addresses in `RCPT TO` — with the RFC 5322 header
  fields the reader sees. That is right for an ordinary send and wrong whenever
  a message is rendered per recipient: with a visible Cc list, every Cc address
  would receive another copy for every recipient.

  When `Envelope` is set it replaces the derived list entirely, so To, Cc and
  Bcc affect only the headers:

      for _, rcpt := range everyone {
          e := base                     // To and Cc describe the whole audience
          e.Envelope = []string{rcpt}   // this copy goes to one address
          e.Bcc = nil                   // never disclose the blind list
          send(e)
      }

- **`ErrEnvelopeUnsupported` and `RejectEnvelope`.** Only the SMTP sender can
  honour an explicit envelope; a provider that hands a recipient list to a
  vendor API cannot separate the two. Those providers reject such a message
  rather than delivering it, because silently falling back to To + Cc would
  send every named recipient one copy *per* recipient — precisely the outcome
  the feature exists to avoid.

## [v0.8.1]

A patch release: two parser fixes, fuzzing, and the documentation that should
have shipped alongside the features in v0.8.0. No API changes.

### Fixed

- **`ParseRawEmail` returned values containing control characters.** A
  malformed header carries them straight through: `net/mail` accepts
  `"To:0\r0"`, and the address came back with the bare CR intact. Once such a
  value is inside an `Email` it goes wherever the caller takes it — a log line,
  a datastore, a reply built by a different mailer. `FormatAddress` refused it
  on the way out, but relying on every consumer to re-check is how one of them
  eventually does not. `From`, `Subject`, `ReplyTo` and the parsed address
  lists are now sanitised at the parse boundary, and an address carrying a
  control character is dropped rather than stripped: turning `0\r0` into `00`
  would fabricate a plausible-looking address nobody wrote.

- **`ParseEmailAddress` returned an address containing a newline.** Its lenient
  fallback — which exists for real headers `net/mail` will not accept, such as
  an unquoted comma in a display name — handed back whatever sat between the
  angle brackets, so `<0\n0>` produced an address with a line break. That value
  reaches `client.Mail` on the SMTP path; `net/smtp` happens to reject CR and
  LF in a command argument, but relying on a downstream library to catch a
  value this one produced is not a defence. Illegal characters are now rejected
  with `ErrIllegalAddress`.

### Added

- **Fuzz targets for every parser and HTML builder** (`fuzz_test.go`,
  `outlook/fuzz_test.go`), and a CI job that runs them on each push.

  They assert invariants rather than the absence of a panic: no header-derived
  value may carry a control character, no rendered message may contain a
  header the caller did not set, and untrusted input passed to an `MSO*`
  builder may contribute text but never markup structure. Both bugs above were
  found within seconds of the first target existing.

  Crashing inputs are committed under `testdata/fuzz/`, so each becomes a
  permanent regression case. `go test ./...` replays every seed and every
  committed crasher, so regression protection costs nothing on each push;
  discovery — which wants minutes per target — runs nightly in its own
  workflow rather than blocking a pull request.

- **A package overview and twenty runnable examples.** pkg.go.dev previously
  showed a single sentence for the whole library, and there were no `Example`
  functions at all. Fourteen of the examples execute as tests, favouring the
  cases that are easy to get wrong — a soft bounce does not suppress,
  one-click unsubscribe needs an https target, an address containing a line
  break is dropped rather than escaped — so the documentation and the
  behaviour cannot drift apart.

## [v0.8.0]

### Breaking

- **The deprecated Outlook aliases are gone.** The `MSO*` builders,
  `ToOutlookHTML`, `IsOutlookCompatible`, `ButtonConfig` and
  `MSOPreheaderMaxLength` now live only in `github.com/gsoultan/gsmail/outlook`.
  Change the import and drop the `gsmail.` prefix; the functions are unchanged.

- **Providers no longer sniff `Body` for markup.** `Body` is `text/plain` and
  `HTMLBody` is `text/html`, as the field names always said. Six sites across
  four providers each re-derived this, and the heuristic misread ordinary
  prose: `"Please review <p1> pricing"` was sent as HTML and the recipient's
  renderer swallowed the pseudo-tag, losing a word from the sentence.

  If you assign HTML to `Body` directly, move it to `HTMLBody`. `SetBody`
  is unaffected — it already routes HTML to `HTMLBody`, and sniffing a
  *template* is a convenience the caller opted into rather than a guess about
  a field. `providertest.RoutesBodiesByField` prevents any provider
  reintroducing it.

- **`ValidateEmailExistence` is removed.** Deprecated since v0.5.0. Callback
  verification is unreliable and gets the sending host blocklisted; build a
  `Validator` and read the caveats on `CheckMailbox`.

- **Internal plumbing is no longer exported:** `BuildMessage`, `HasHeader` and
  `ParseRetryAfter`. `BuildMessage`'s `*[]byte` parameter existed so a pooled
  buffer could be reused, which is an implementation detail rather than an
  API — use `RenderMessage` for a message you keep or `WithMessage` for one you
  only read. `NewHTTPError` and `DrainAndClose` remain exported: an out-of-tree
  provider needs both to participate in the retry contract.

### Changed

- Every provider type now documents that its fields are read on each operation
  and must be configured before first use. `SetRetryConfig` is the exception
  and is safe to call at any time.

### Added

- **RFC 8058 one-click unsubscribe.** Gmail and Yahoo have required this of
  bulk senders since February 2024, and the requirement is a *pair* of
  headers. `SetOneClickUnsubscribe` sets both and insists on an https target;
  `RequireOneClickUnsubscribe` refuses to send without them. Plain http is
  rejected: an unsubscribe URL carries a token identifying the recipient.

- **`FailoverSender` and `RateLimitedSender`.** Failover moves on only for
  failures worth retrying elsewhere -- a permanent rejection means the message
  is the problem, not the provider. Rate limiting avoids provoking a 429
  rather than reacting to one; `Limiter` is an interface and `TokenBucket` is
  included so the common case needs no new dependency.

- **`CachingTokenSource`.** `TokenSource` is called on every send and every
  retry, so an uncached one is a round trip per message. Refresh is
  single-flighted and renews ahead of expiry.

- **`gsmailtest`.** `providertest` serves provider authors; this serves the
  far larger group writing applications with gsmail, who were all writing the
  same fake sender. Recorded messages are snapshots, address matching is
  normalised, and failure messages print what *was* sent.

- **OpenTelemetry metrics** in `otelgs`. Tracing answers "what happened to
  this message"; metrics answer "is sending healthy right now". Errors are
  split into permanent and retryable series, since that decides whether to
  page. No attribute carries an address or subject -- unbounded cardinality as
  well as a privacy problem.

## [v0.7.0]

### Added

- **Suppression.** `ParseBounce` and the webhook parsers told you an address
  was dead and nothing consumed that, so the next send went out anyway --
  which made bounce handling decorative. `Suppressor` is a one-method
  interface over whatever store holds your bounce history;
  `SuppressionInterceptor` removes suppressed recipients and fails the send
  with `ErrAllRecipientsSuppressed` when none remain.

  It fails closed: a list that cannot be reached is not evidence an address is
  deliverable. Only hard bounces suppress, because a soft bounce is a full
  mailbox and suppressing on one permanently cuts off a live recipient.
  Addresses are normalised via `NormalizeAddress`, so a bounce recorded for
  `Alice <Alice@Example.COM>` suppresses `alice@example.com`.

- **Mailbox selection and IMAP message operations.** `INBOX` was hardcoded in
  three places, so Archive, labels and shared folders were unreachable.
  `imap.Receiver.Mailbox` selects the folder and `Mailboxes()` lists them.

  Nothing could be modified either, so every poll re-processed the same
  messages. Fetches now carry `Email.UID` and `Email.Mailbox`, and
  `MarkSeen`, `MarkUnseen`, `Flag`, `Unflag`, `MarkDeleted`, `Delete`, `Move`
  and `UIDsOf` act on them. `Delete` expunges, because setting `\Deleted`
  alone leaves the message visible to other clients. An empty UID set is
  refused rather than ignored: an empty `SeqSet` can be read as *everything*.

- **`pop3.Receiver.DeleteAfterRetrieve`.** POP3 has no server-side read state,
  so without `DELE` every poll returns the whole mailbox again. Off by default
  because deletion is irreversible; it deletes only messages that were both
  retrieved and parsed, and only after the whole batch succeeded.

## [v0.6.0]

Tests, documentation and one delivery fix. No API changes.

### Fixed

- **SMTP retried permanent delivery failures.** A `550` reply was wrapped in a
  plain error, so `IsRetryable` defaulted to true and the message was sent four
  times. Repeated delivery to an address the receiver has already rejected is
  not just wasted work, it is a deliverability signal counted against the
  sender. SMTP reply codes are now classified the way RFC 5321 defines them:
  4xx transient, 5xx permanent. This is what `HTTPError` already did for the
  API-backed providers.

### Added

- **`providertest.RunSMTP`**, extending the conformance suite to SMTP. It
  asserts the same message-level contract as the HTTP suite against a message
  decoded off the wire, plus the cases only SMTP has: Bcc must reach RCPT TO
  and must *not* appear in the message headers, and a generated message must
  carry Date and Message-ID. The SMTP sender is run through it both with and
  without the connection pool.

  It found the 550 retry bug above on its first run, which is the second time
  extending this suite to a new transport has immediately turned up a real
  defect.

## [v0.5.0]

### Added

- **`providertest`, a conformance suite for `Sender` implementations.** Every
  provider here independently got the same handful of decisions wrong —
  dropping `Email.Headers`, retrying a permanent 4xx, sending a `cid:`
  attachment as a plain attachment, swallowing the provider's error text. Those
  are not hard problems; they are easy to forget on the fourth provider. The
  suite makes forgetting impossible, and it is exported so a provider outside
  this module can hold itself to the same contract. All four providers pass it.

  It earned its keep immediately: on first run against SES it caught
  `BuildMessage` returning a bare error for an illegal header name, so the SMTP
  and SES paths would retry a malformed header three times while the API
  providers correctly treated it as permanent.

- **Webhook verifiers validated against official sources.** The SNS canonical
  string, the SendGrid signing scheme and the Mailgun HMAC construction were
  each checked against the vendor's own documentation and reference
  implementation rather than against my reading of them. This surfaced two
  defects — see below. `TestSNSCanonicalStringMatchesAWSDocumentedExample` now
  pins the format to the worked example in AWS's documentation.

### Fixed

- **SNS: per-message-type signable-field lists were wrong.** AWS's reference
  validator uses one list for all types and includes a field when present.
  Type-specific lists drop a `Subject` from a `SubscriptionConfirmation` and
  reject the message as forged.

- **SNS: an unrecognised `SignatureVersion` silently fell back to SHA-1.**
  Anything other than `"1"` or `"2"` is now rejected, as is an unrecognised
  message `Type`.

- **`BuildMessage` marks its caller-input errors permanent.** An illegal header
  name and `ErrConflictingContentType` are now wrapped in `NonRetryable`, so
  the SMTP and SES paths agree with `CustomHeaders`.

### Changed

- **The Outlook HTML builders moved to `github.com/gsoultan/gsmail/outlook`.**
  They are a rendering concern with a different risk profile from mail
  transport: every one produces markup that becomes the template source for
  `SetHTMLBody`, where `html/template`'s contextual escaping does not apply.
  Deprecated aliases remain in the root package, so **nothing breaks** — switch
  the import and drop the `gsmail.` prefix at your convenience. The aliases go
  away at v1.

- Both packages now share `internal/bufpool` rather than each holding a pool.

### Testing

- POP3 went from **0% to 66.7%** coverage, IMAP from **2.1% to 50.7%**, SES
  from **0% to 71.2%**. The new `outlook` package sits at 94.1%.
- Added fake IMAP and POP3 servers so the receive paths — the ones that parse
  untrusted network input — are exercised end to end.

### Breaking

- **`BaseProvider.RetryConfig` is no longer an exported field.** It was an
  exported field guarded by an unexported mutex, and its own documentation
  invited callers to assign it directly — which raced with `GetRetryConfig`
  reading it under that lock (confirmed under `-race`). The configuration now
  lives in an `atomic.Pointer`. Use `SetRetryConfig`, which was already the
  interface method and is safe to call concurrently with `Send`.

### Concurrency

- **Fixed a data race and a protocol violation in `imap.Idle`.** The loop ran
  `SEARCH` and `FETCH` on the connection while the IDLE goroutine still held
  it. An IMAP connection carries one command at a time, so this was both a race
  on the go-imap writer and illegal on the wire. `Idle` now runs a proper
  idle → interrupt (`DONE`) → work → re-idle cycle.

- **Fixed `imap.Idle` deadlocking under a burst of unilateral updates.** go-imap
  delivers updates on the connection's reader goroutine; nothing drained that
  channel during a fetch, so the reader blocked and the response the fetch was
  waiting for could never arrive. Updates are now drained continuously and
  coalesced into a single pending signal.

- **Fixed a data race on the message counter in `imap.fetch`.** The index
  counter was shared between the indexer goroutine and the collector. Workers
  abandon their input channel when the context is cancelled, which broke the
  happens-before chain the old code relied on. Ordering is now derived from the
  collected indices and the counter is goroutine-local.

- **Fixed `imap.fetch` leaving a FETCH in flight on cancellation.** Returning
  early left a command running on a connection the caller was about to log out
  of. The context watchdog now calls `Terminate()` so the command fails fast,
  and `fetch` always waits for it before returning.

- **Bounded the SNS signing-certificate cache.** It was an unbounded `sync.Map`
  keyed by a URL taken from the request body. Now capped at
  `maxCachedSigningCerts` (32) with eviction.

### Performance

Measured with `go test -bench` on the rendering path:

- **Header emission is now linear instead of quadratic.** `writeHeader` called
  `HasHeader` against the whole growing buffer for every header. A message with
  64 custom headers went from **118.6 µs to 15.2 µs (7.8× faster)** and from
  29.5 KB to 5.0 KB per render; 32 headers improved 3.6×. Only the caller's
  buffer prefix is scanned now.

- **The buffer pool actually pools.** `maxBufferSize` was 4 KiB, which any real
  HTML email exceeds, so every rendered message was discarded instead of
  recycled. Raised to 64 KiB, with the initial capacity raised from 1 KiB to
  4 KiB.

- **`base64MIMEWriter` no longer allocates per line.** It built `[]byte("\r\n")`
  inside the wrap loop, which escaped into the `io.Writer` call and heap
  allocated every 76 characters — the single largest allocation source when
  rendering a message.

- **The `From` address is parsed once instead of twice.** `generateMessageID`
  re-ran `mail.ParseAddress` on the same value `FormatAddress` had just parsed;
  RFC 5322 parsing was the top allocation source. The domain is now extracted
  by a validated scan.

- Together these take a plain message from **82 to 44 allocations** per render
  (2443 → 2009 B/op).

- **`GetRetryConfig` no longer contends.** Every `Send` calls it, and the
  `RWMutex` read lock cost **51.7 ns/op under parallel load versus 4.2 ns
  single-threaded**. The atomic pointer removes the contention entirely.

### Breaking (earlier entries)

- **`Email.SetBody` routes HTML to `HTMLBody`.** It sniffs the rendered
  template and stores the result in `HTMLBody` (HTML) or `Body` (plaintext).
  Previously HTML was left in `Body`. Code that reads `email.Body` after
  `SetBody` with an HTML template now sees an empty slice.
  Use `SetHTMLBody` or `SetTextBody` to choose explicitly and skip the sniffing.

- **Buffer helpers are unexported.** `GetBuffer`, `PutBuffer`,
  `NewBufferWriter`, `BufferWriter`, `UnsafeStringToBytes` and
  `UnsafeBytesToString` are gone from the public API. They exposed a pooled
  slice whose lifetime callers could not see. Use `RenderMessage` for a message
  you keep, or `WithMessage` for a message you only read inside a callback.

- **`BuildMessage` returns an `error`.** It reports `ErrConflictingContentType`
  and invalid header names instead of emitting an unparseable message.

- **`Receive` and `Search` reject a non-positive `limit`** with
  `ErrInvalidLimit`. Previously `limit` flowed straight into `make(chan)` and a
  worker count: `0` deadlocked with no context escape and a negative value
  panicked.

- **Minimum TLS version is now 1.2** for both SMTP and IMAP when `MinVersion`
  is unset (was 1.1, which RFC 8996 deprecates). `CipherSuites` now defaults to
  nil, deferring to the Go standard library instead of a hand-maintained list
  that pinned CBC and non-forward-secret `TLS_RSA_*` suites. Set the fields
  explicitly if you need the old behaviour.

- **OAuth authenticators refuse plaintext connections.** `NewXOAUTH2Auth` and
  `NewOAuthBearerAuth` return `ErrInsecureAuth` rather than hand a bearer token
  to a STARTTLS-stripping man in the middle. Loopback is exempt; use the
  `*Insecure` constructors for a trusted local relay.

- **`otelgs.SendInterceptor` no longer records personal data.** The sender,
  recipients and subject are replaced with counts, matching
  `gsmail.LoggerInterceptor`. Use `otelgs.VerboseSendInterceptor` for the
  previous behaviour.

- **`MSOBulletList` escapes its `items` and `bullet` arguments** as text.
  Markup passed in those parameters is now rendered literally. Compose markup
  in the surrounding template instead.

### Security

- **Escaped every `MSO*` helper.** Text, attribute and URL parameters were
  interpolated into HTML with `fmt.Sprintf` and no escaping, so a display name
  or link from user input could break out of an attribute or inject markup.
  URLs are now restricted to `http`, `https`, `mailto`, `tel` and `cid`, so
  `javascript:` and `data:` payloads become an inert `#`.
  This matters more than usual because the output is the *template source* for
  `SetHTMLBody`, which `html/template` treats as trusted: contextual
  auto-escaping never sees it.

- **Added webhook signature verification** (`webhook.go`). The `Parse*Webhook`
  functions accept unauthenticated input, so a forged hard bounce could
  suppress a real customer. New verifiers:
  `MailgunVerifier` (HMAC-SHA256), `SendGridVerifier` (ECDSA P-256),
  `PostmarkVerifier` (HTTP Basic) and `SNSVerifier` for SES. All reject
  replays outside `DefaultWebhookTolerance`; `SNSVerifier` pins the signing
  certificate URL to an AWS SNS host and supports a topic ARN allowlist.

- **SES no longer clobbers the ambient AWS credential chain.** Static
  credentials are only applied when both `AccessKey` and `SecretKey` are set;
  empty strings previously overrode IAM roles, environment variables and
  profiles. This matches the behaviour `SetBodyFromS3` already had.

- **Bounded remote template reads.** `SetBodyFromURL` and `SetBodyFromS3` read
  at most `MaxTemplateSize` (8 MiB) and report `ErrTemplateTooLarge`.

### Fixed

- **SMTP pool: connections were stranded on a waiter timeout.** A waiter whose
  context expired as `Put` handed it a connection left that connection live, in
  `p.active`, and counted against `MaxOpen` forever. Leaking `MaxOpen` of them
  wedged the pool permanently.

- **SMTP pool: `Close` drove the open count negative** by zeroing it while
  connections were still checked out, so the later `Put` decremented again.

- **IMAP: `fetch` no longer hangs when the server stalls.** The final receive
  on the fetch result now also selects on `ctx.Done()`.

- **Attachment filenames are always quoted, with an ASCII fallback.**
  `mime.FormatMediaType` emitted `filename=image.png` for simple names and only
  `filename*=utf-8''...` for non-ASCII ones; older Outlook mishandles both and
  falls back to `ATT00001.dat`. Content-ID is emitted as `Content-ID` rather
  than the canonicalised `Content-Id`.

- **`BuildMessage` errors are no longer discarded** by the SMTP and SES
  senders, which previously sent the partial buffer.

- **`Email.Headers` reaches every transport.** `List-Unsubscribe`,
  `In-Reply-To`, `References` and `X-*` headers were silently dropped by the
  SendGrid, Mailgun, Postmark and SES providers while working over SMTP.
  Gmail and Yahoo require `List-Unsubscribe` from bulk senders. The new
  `CustomHeaders` helper applies the same reserved-name filter and validation
  everywhere.

- **HTTP providers classify errors.** SendGrid, Mailgun and Postmark now return
  `*HTTPError`, so a 4xx is permanent and is not retried four times, and a 429
  honours `Retry-After`. Postmark errors now carry the response body, which
  names the `ErrorCode`.

- **SES applies `DKIMConfig` to every message.** It previously signed only
  messages that already needed the raw path, so a plain message went out
  unsigned.

- **`pop3.Receiver.InsecureSkipVerify` is wired up.** It was declared and never
  read, so setting it did nothing.

- **SendGrid marks a `cid:` attachment `inline`** instead of `attachment`,
  which left the image broken in the body and duplicated at the bottom.

- **`DrainAndClose` drains up to 1 MiB** instead of 4 KiB, so connections with
  a larger response body can actually be reused.

### Added

- `CustomHeaders`, `CheckLimit`, `ErrInvalidLimit`, `MaxTemplateSize`,
  `ErrTemplateTooLarge`.
- `postmark.Sender.MessageStream` for Postmark broadcast streams.
- `otelgs.VerboseSendInterceptor`; spans now set an explicit status code.
- `smtp.DefaultMinTLSVersion`, `imap.DefaultMinTLSVersion`.

### Changed

- SendGrid, Mailgun and Postmark build their request body once instead of
  re-encoding it on every retry attempt.
- SendGrid rejects an email with neither `Body` nor `HTMLBody` before sending.
- SMTP rejects a message with no recipients before connecting.
