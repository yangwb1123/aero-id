# Data Retention Policy

> Last updated: 2026-10-15
> Applies to: aero-id v0.1.x

This document defines the TTL-based cleanup strategy for every table that
grows unboundedly. Cleaners run as background goroutines inside the aero-id
process and are configured via `config.yaml` under `data_retention.*`.

---

## Current control-plane exports and lifecycle

The table index below primarily describes legacy compatibility cleaners; it is
not the complete control-plane retention policy. Canonical account links,
operations, command intents, event receipts and the immutable audit ledger have independent
retention/hold rules. Temporary export deletion does not authorize ledger
purging or source-system erasure.

Account and audit exports keep encrypted content in access-controlled,
TTL-bound storage. New job results and checkpoint continuations contain only
bounded metadata. Historical job reads omit embedded content, but this does
not clean previously persisted copies. With deterministic storage, the original
key, digest, size and TTL are checkpointed before Put; lost acknowledgements
remain unknown and recovery does not regenerate content or extend its TTL.

Publication and final download admission use the same local account lock as
erase (account → job). An erase that commits first rejects admission; one-time
consumption and successful-read audit are atomic. Bytes admitted/sent before
erase cannot be recalled and may arrive afterwards. Cross-region disposition,
stale replicas, old writers, late remote writes after disposal, historical
content retention and Legal Hold/source deletion acceptance remain separate
work—not claims closed by these local transactions.

Download checks require the current verified reader's direct `account.export`, or
both `audit.export` and `audit.read` for audit exports, before and after object IO.
Each admission check shares a three-second grant budget and rejects missing/late
or unavailable authority without a legacy/owner fallback. An authorization refusal does not
consume the pointer, delete/regenerate content, extend TTL or append a successful
read fact. This does not authorize retention cleanup or release a Legal Hold;
already-admitted bytes cannot be recalled after revocation. Download responses
are `no-store`, not a browser/storage erasure guarantee.

Expiration filtering happens before the bounded cleanup limit. Unknown jobs,
consumed pointers awaiting confirmed deletion and lease-expired running
artifacts remain eligible through their internal checkpoint. Object deletion
runs outside database transactions; a checkpoint is removed only after deletion
is confirmed (including NotFound). Physical deletion timing still depends on
storage availability and deployment lifecycle/retention policies.

New audit exports can use authenticated 64 KiB frames when
`export.audit_framed_artifacts` is enabled. Existing account and audit artifacts
remain readable in V1. V2 recovery verifies the original object in one pass and
retains its original pointer and expiry. The download path verifies the whole
object, its authenticated final frame, and its checkpoint digest before the
current grants and database admission are checked again. An API process stages
only ciphertext in a private anonymous local file. It serves the verified file
after admission, including after a one-time deletion of the original object.
The API releases the staging allocation on failure and close. An already
admitted connection may still end before all bytes arrive.

Implementation: `internal/service/sync_artifact_{prepare,resume,validation}.go`,
`internal/service/sync_export_download.go` and
`internal/repository/sync_job_export_{fence,download,cleanup}.go`.

Command intents contain bounded, normalized/redacted plan and receipt metadata,
not tokens or source content. Their five-minute `expires_at` limits new confirmed
receipt admission, not historical retrieval, retention or Legal Hold. No automatic
intent purge is enabled; migration `000072` refuses rollback while any intent
exists. Expiry must not discard an uncertain execution receipt or authorize a
second command under a new key. Web previews now support read-only original-intent
and receipt recovery on expiry/conflict; browser pointers retain the original ID/key
and an immutable-metadata hash without payloads. A prepared GET is not proof that an
old admitted execution cannot commit, so the UI does not discard/renew intents or
mint replacement keys on expiry or a prepared/NotFound read. Confirmed erase pointers
are retained across refresh.

Explicit `POST /v1/command-intents/:id/abandon` now closes only the verified original
caller's unexecuted preview. It shares directory → epoch → account → intent locks
with Execute, uses the original version/digest and commits a durable fact atomically.
If Execute won, it returns the original executed receipt; it does not cancel that
Job/Operation or its unknown/in-flight effects. If withdrawal won, the immutable
`abandoned` version 2 outcome prevents later receipt creation. Plan, original key,
expiry and facts remain unchanged/retained; no source call, cleanup or Legal Hold
release occurs. Closing one's own unsent preview needs verified original identity,
not renewed generation/source privileges. Any new preview still needs those privileges.
Migration `000073` adds database-clock closure metadata and a terminal guard; its
down migration refuses to remove abandonment proof even after preview expiry.

Browser storage retains bounded original UUID/hash/key pointers plus disposition
flags, not plans or confirmation text. A local flag is not authority: before an
explicit new preparation, retained closures are re-read with GET under one overall
15-second budget and matched to immutable metadata. Prepared/NotFound/outage,
wrong caller/target, corruption or late state regression fail closed. Original-key
GET lookup also recovers missing IDs without another preparation; NotFound cannot
prove an older preparation will never arrive. This is local admission disposition,
not distributed cancellation or retention acceptance. A hold-aware intent retention
policy, physical metadata/history cleanup and real browser/WAN/old-writer acceptance
remain separate work. No automatic intent purge is enabled.

## Sync projection application receipts

Before storing a newly returned summary replay, Sync and Reconcile lock the
account disposition and check the current job lease. A committed erase stops
this admission and records the audited `account.erased` execution block.
Replay payloads saved before the erase and their existing receipt digests
remain subject to history and hold rules.

With `account.sync_projection_visibility` enabled on schema `000076`, a successful
local summary transaction can seal up to eleven approved dataset references.
Each reference holds the private local snapshot ID and a random write revision.
The receipt also holds the original replay digest, source, execution attempt,
region and writer epoch. It contains no source payload, credentials or resource
content. Existing snapshots acquire a revision on their first subsequent write.

Receipts follow their parent job replay lifetime. A snapshot deletion removes
its contents while the private receipt can still record that the original row
is missing. An inactive account is ineligible for the observation API. Local
observation adds a redacted ledger fact governed by existing hold and retention
rules. A physical job-history retention schedule and cross-region disposition
require separate release acceptance.

## Callback operational metadata and evidence

Callback delivery list/detail reads select bounded current-row metadata and commit
independent `callback.deliveries.read` / `callback.delivery.read` facts in the same
transaction before returning it. They do not load signed payloads, receiver bodies,
endpoints, worker identifiers or subscription ciphertext. Unknown historical errors
are mapped to fixed safe codes. This read-model boundary does **not** physically
redact or purge previously stored delivery payloads/responses/ciphertext; metadata
reads and the UI do not authorize erasing them or releasing a hold. Read facts use
existing immutable-ledger retention/hold rules, not the HTTP idempotency cache TTL.

Migration `000077` adds subscription send pause metadata and an audited
revision. Paused subscriptions can still receive queued events and previously
admitted deliveries can settle. Dead-letter retention and Legal Hold continue
to follow their existing policies.

Migration `000075` adds all-writer local delivery revisions and durable `callback_replay`
intent receipts; they follow the existing immutable-fact/intent hold and retention boundaries.
They are not attempt history, receiver acknowledgments or deletion authority. Original
payload, response evidence, signing secret, event ID and attempt count remain unchanged
by the new queue command. `abandon` closes only unexecuted intent admission; neither it
nor preview expiry cancels a send, purges evidence or releases Legal Hold.
The Web retains callback queue-receipt UUID/hash/key pointers through refresh and
supports an explicit GET-only operator acknowledgment. This acknowledgment is not
an authoritative delivery status, receiver-completion receipt or cancellation/purge
fact. All related abandoned/acknowledged pointers are live-verified before another
explicit preview, with a 15-second aggregate read budget. The 16-pointer browser cap
includes these entries and is not physical retention or permission to evict evidence.

Migration `000074` adds `(subscription_id, id DESC)` and filtered-status keyset indexes;
it changes no retention policy or authoritative command state. Current local delivery
rows and timestamps are not attempt history, a receiver completion receipt or a causal
watermark. The optional automatic callback DLQ purge guard is described below.
Subscription deletion and hold-aware callback history remain separate work.
Registration/replay HTTP cache expiry is likewise not permission to forget unknown
outcomes or mint new intent.

### Optional tenant Hold protection for automatic callback dead-letter purge

`callback.protect_held_dead_letters` (`AERO_ID_CALLBACK_PROTECT_HELD_DEAD_LETTERS`)
defaults to `false`. Enabling it preserves aged callback deliveries with status
`dead_letter` when the subscription's tenant exactly matches both the tenant and
scope ID of an active `tenant` Legal Hold. A timed hold stays active until its
expiry on the database clock. Account and actor holds keep their existing scope.

The purge synchronizes its hold check with hold writes in the regional database.
Contention defers the whole delivery purge batch and appears under
`aero_control_audit_dead_letter_purge_failures_total{kind="delivery"}`. A later
worker tick can purge eligible rows again after the hold expires or is lifted.
This setting leaves replay, active sends, audit publication retention and manual
subscription deletion on their existing paths. Subscription deletion can still
cascade to every delivery on that subscription. Hold management uses the
existing authorization policy, including the current `audit.read` gate.

Pause the automatic purge through `audit_governance.purge_pause` on every worker
before a mixed-version rollout. Resume only after all previous purgers have been
replaced and protection is enabled on every worker running the purge. The
guarantee covers this local automatic deletion path. Manual deletion,
cross-region retention and external evidence storage remain separate policies.

## Table Index

| Table | Retention | Clean Interval | Clean Condition | Business Justification |
|-------|-----------|---------------|-----------------|----------------------|
| `idempotency_keys` | 24h | 1h | `expires_at < NOW()` | Idempotent responses are safe to replay within TTL; beyond that the client must retry |
| `audit_events` | 90 days | 1h | `created_at < NOW() - 90d` | Audit logs are for incident response & compliance; 90d satisfies most audit requirements |
| `notifications` | 30d (read), 90d (unread) | 1h | `read_at < NOW() - 30d` OR `created_at < NOW() - 90d` | Read notifications older than 30d are stale; unread older than 90d come from inactive users |
| `outbox_events` | 7d (dead letter), 30d (published) | 1h | `dead_letter AND created_at < NOW() - 7d` OR `published_at IS NOT NULL AND created_at < NOW() - 30d` | Dead letters are diagnostic; published events are historical |
| `file_shares` | Permanent | N/A | N/A | Share links have indefinite business meaning |
| `user_blocks` | Permanent | N/A | N/A | Block relationships are indefinite |
| `storage_refs` | 90d (orphaned) | 1h | `file_id IS NULL AND created_at < NOW() - 90d` | Orphaned refs from failed uploads are safe to clean |
| `unread_counts` | Permanent | N/A | N/A | One row per active user; bounded by user count |

---

## Cleaner Configuration

All cleaners are **OPT-IN**: they only start when the corresponding
`clean_interval` and `retention` are both set to positive values in config.

### 1. Audit Events Cleaner

**File:** `internal/repository/audit.go` — `RunAuditCleaner`

```yaml
data_retention:
  audit_retention: 2160h        # 90 days; 0 = never purge
  audit_clean_interval: 1h      # 0 = disabled
```

**SQL (batched):**
```sql
DELETE FROM audit_events
WHERE id IN (
  SELECT id FROM audit_events
  WHERE created_at < NOW() - INTERVAL '90 days'
  ORDER BY created_at ASC, id ASC
  LIMIT 1000
);
```

**Batch size:** 1000 rows, 100ms pause between batches.

### 2. Notifications Cleaner

**File:** `internal/repository/notification.go` — `RunNotificationCleaner`

```yaml
data_retention:
  notification_retention: 720h          # 30 days for read notifications
  notification_unread_retention: 2160h  # 90 days for unread notifications
  notification_clean_interval: 1h
```

**SQL (batched):**
```sql
-- Read notifications past retention
DELETE FROM notifications
WHERE id IN (
  SELECT id FROM notifications
  WHERE read_at IS NOT NULL AND read_at < NOW() - INTERVAL '30 days'
  ORDER BY created_at ASC, id ASC
  LIMIT 500
);

-- Unread notifications past retention
DELETE FROM notifications
WHERE id IN (
  SELECT id FROM notifications
  WHERE read_at IS NULL AND created_at < NOW() - INTERVAL '90 days'
  ORDER BY created_at ASC, id ASC
  LIMIT 500
);
```

**Batch size:** 500 rows per sub-query, 100ms pause between batches.

### 3. Outbox Events Cleaner

**File:** `internal/outbox/repository.go` — `RunOutboxCleaner`

```yaml
data_retention:
  outbox_dead_letter_retention: 168h   # 7 days
  outbox_published_retention: 720h     # 30 days
  outbox_clean_interval: 1h
```

**SQL (batched):**
```sql
-- Dead letters past retention
DELETE FROM outbox_events
WHERE id IN (
  SELECT id FROM outbox_events
  WHERE dead_letter = true AND created_at < NOW() - INTERVAL '7 days'
  ORDER BY created_at ASC, id ASC
  LIMIT 500
);

-- Published events past retention
DELETE FROM outbox_events
WHERE id IN (
  SELECT id FROM outbox_events
  WHERE published_at IS NOT NULL AND created_at < NOW() - INTERVAL '30 days'
  ORDER BY created_at ASC, id ASC
  LIMIT 500
);
```

**Important:** Events that are still being retried (`published_at IS NULL AND
dead_letter = false`) are **never** touched by the cleaner.

**Maintenance pause (`data_retention.purge_paused`):** the cleaner can be
suspended for maintenance flows such as dead-letter replay
(`cmd/audit-replay`, which recovers dead-lettered `audit_publications` and
`callback_deliveries` rows). With `purge_paused: true` every tick performs **no
purge work** — no SELECT, no DELETE; every `outbox_events` row (dead-letter or
published) is preserved bit-for-bit. The flag is static per boot (config is
loaded once; "purge resumes" means the next restart with the flag cleared) and
is validated so it is accepted only while the cleaner is actually wired
(`outbox_clean_interval > 0` and `outbox_dead_letter_retention > 0`). Negative
retentions are rejected at load: a negative bound would put the cutoff in the
future and purge every eligible row on the next tick.

```yaml
data_retention:
  outbox_dead_letter_retention: 168h   # 7 days
  outbox_published_retention: 720h     # 30 days
  outbox_clean_interval: 1h
  purge_paused: false                  # maintenance: suspend retention purge
```

### 4. Idempotency Keys Cleaner

**File:** `internal/idempotency/store.go` — `RunCleaner`

```yaml
server:
  http:
    idempotency_ttl: 24h  # TTL is built-in; cleaner runs at 1h interval
```

The `idempotency_keys` table has a pre-existing TTL-based cleanup mechanism
(`RunCleaner(time.Hour)`) that deletes rows where `expires_at < NOW()`.

---

## Implementation Pattern

Every cleaner follows the same pattern established by `RunAuditCleaner`:

```go
func RunAuditCleaner(repo AuditRepository, log *zap.Logger,
    retention time.Duration, interval time.Duration) func() {
    if interval <= 0 {
        return func() {}
    }
    t := time.NewTicker(interval)
    done := make(chan struct{})
    go func() {
        ctx := context.Background()
        for {
            select {
            case <-t.C:
                cutoff := time.Now().UTC().Add(-retention)
                deleted, err := repo.PurgeOlderThan(ctx, cutoff, 0)
                if err != nil {
                    log.Warn("audit purge failed", zap.Error(err))
                } else if deleted > 0 {
                    log.Info("audit purge complete",
                        zap.Int64("deleted", deleted),
                        zap.Time("cutoff", cutoff))
                }
            case <-done:
                t.Stop()
                return
            }
        }
    }()
    return func() { close(done) }
}
```

Key invariants:
1. **OPT-IN:** Cleaners only start when `clean_interval > 0` **and** `retention > 0`
2. **Batched deletes:** Every purge uses `DELETE ... WHERE id IN (SELECT id ... LIMIT N)` with a pause between batches to avoid saturating the DB
3. **Graceful shutdown:** The stop function closes a channel to terminate the goroutine; `App.shutdown()` calls it before `http.Server.Shutdown`
4. **Observability:** Each successful purge logs the number of deleted rows at `info` level; errors are logged at `warn`

---

## Monitoring

| Metric | Type | Description | Labels |
|--------|------|-------------|--------|
| `aeroid_gc_rows_purged_total` | Counter | Rows purged by each cleaner | `table` (audit_events, notifications, outbox_events) |

**Recommended dashboard panels:**
- Per-table purge rate (rows/hour)
- Oldest row age per table (gauge)
- Cleaner error count

---

## Tables Excluded from Cleanup

The following tables never grow unboundedly and are excluded from TTL cleanup:

| Table | Reason |
|-------|--------|
| `files` | Soft-deleted; actual blob cleanup is handled by the Storage GC sweep (`storage.gc.*` config) |
| `file_shares` | Business semantic is permanent; bounded by number of active share links |
| `messages` | Business semantic is permanent; user-generated content should not be auto-deleted |
| `comments` | Same as messages |
| `user_blocks` | Block relationships are indefinite |
| `unread_counts` | One row per active user; bounded by user count |
| `users` | Legacy compatibility projection; human identity is Snaplink-owned. Canonical `accounts` links/tombstones are separate authoritative control-plane records, not covered by this legacy cleaner table. |
| `storage_refs` | Only orphaned refs are cleaned (see table above); active refs are permanent |
