# Outhaul — Architecture

Outhaul is an open-source, self-hosted PaaS: a single Go binary plus SQLite that
turns a fresh VPS into a git-push-to-deploy platform by orchestrating Docker and
Traefik. It is positioned as a minimal alternative to Dokploy/Coolify — one
~22 MB binary, no Node, no Postgres, installed with `curl | sh`.

This document is the source of truth for the **locked architecture**, the
**package layout**, and the **deployment state machine**. Get the state machine
right here before writing the worker.

---

## Locked decisions (do not revisit)

- **Language/binary.** Go 1.24+, single module, single static binary. Web UI
  embedded via `embed.FS`. No JS build step, ever.
- **Storage.** SQLite via `modernc.org/sqlite` (pure Go, CGO stays off).
  Migrations embedded, run on startup. WAL mode.
- **Docker.** Official `github.com/docker/docker/client` SDK against the local
  socket for all runtime container operations. Builds are the exception and
  shell out (`nixpacks`, `docker build`, `docker compose`) — build tooling is
  CLI-first and streaming its output is the whole job.
- **Reverse proxy.** Traefik, configured through the **Docker provider**
  (container labels), not the file provider. Outhaul starts and manages the
  Traefik container itself.
- **Builds.** Nixpacks (shell out to the `nixpacks` binary) or the repo's own
  Dockerfile (shell out to `docker build`), abstracted behind a `Builder`
  interface so buildpack strategies can be added.
- **HTTP.** `net/http` with stdlib 1.22+ routing patterns. No web framework.
  SSE for log/build streaming, not websockets.
- **Background jobs.** In-process worker with the `deployments` table as the
  queue. No external queue. Deploys for the same app serialize; different apps
  run concurrently. (The opt-in build cap is under "Queue and concurrency
  semantics".)
- **Auth.** Several accounts, with a role per person managed in Outhaul
  (system admin, project admin, project member, project viewer, or no role).
  argon2id password hash, session cookie. The first account, a system admin, is
  created on first boot via a printed one-time setup URL. A system admin can
  also be created on the host with `outhaul admin create`. People can also sign
  in through any OIDC provider (SSO), configured on Settings or in the
  environment; see `docs/SSO.md`. A push token signs `git` in over HTTPS and
  nothing else (opt-in).
  An SSO account is keyed by the provider's issuer and subject, never linked by
  email, has no password, and starts with no role unless one of its provider
  groups is mapped to one. SSO sessions last 8 hours;
  password sessions last 7 days. The last system admin who can sign in with a
  password can't be demoted or removed. A domain row can put the same sign-in in
  front of an app (protected routes, below).
- **Config.** Single `/var/lib/outhaul/` data dir. Env-var overrides. No YAML.

### Milestone 1 scope (this session)

Thinnest end-to-end path: `outhaul serve` → ensure Traefik container exists →
admin logs in → create an app (public Git URL + domain) → **Deploy** clones,
builds with Nixpacks, starts the container with correct Traefik labels, streams
build logs live to the browser via SSE → app reachable on its domain. Plus
`GET /healthz` and graceful shutdown that does not orphan a mid-flight deploy
(mark it failed on restart).

**Out of M1 (leave seams, don't build):** TLS/ACME, webhooks, GitHub App,
private repos, env-var management, multiple users/teams, databases-as-a-service,
metrics, multi-server.

### Milestone 2 (done)

TLS/ACME, env-var management, and app lifecycle (stop/restart/delete) — listed
above as out-of-scope for M1 — are now implemented. Still deferred: webhooks,
GitHub App, private repos, multiple users/teams, databases-as-a-service,
metrics, multi-server.

Design decisions from M2: env values are encrypted at rest with NaCl
`secretbox` and a local `secret.key`, and secrets are injected into the
runtime container only, never into the build. Deploys are health-gated — the
new container is polled before cutover, so a failed build never disrupts the
running app. App runtime state is derived from Docker rather than stored as a
desired-state column; the `unless-stopped` restart policy handles reboot.
HTTPS is Traefik + Let's Encrypt HTTP-01, enabled by setting
`OUTHAUL_ACME_EMAIL`, with a config-hash drift check that recreates the
Traefik container when its desired config changes.

**Cloudflare Tunnel (optional ingress).** When a connector token is set
(Settings → Cloudflare Tunnel, stored sealed in `settings`), Outhaul runs a
`cloudflared` container on the shared network and flips Traefik to a plain-HTTP
posture: no `:443`, no ACME, no redirect, and no published host ports. Public
traffic arrives over the outbound tunnel and Cloudflare terminates TLS at its
edge; every Cloudflare public hostname points at `http://outhaul-traefik:80`,
which Traefik routes by Host header as usual. The tunnel takes precedence over
`OUTHAUL_ACME_EMAIL` when both are set. Apps deployed while the tunnel was the
ingress are labelled HTTP-only (no Let's Encrypt cert), so after disabling the
tunnel they should be redeployed to regain HTTPS routing.

**Local CA (LAN ingress).** With `OUTHAUL_LOCAL_CA=true`, Traefik keeps the
websecure entrypoint and the HTTP→HTTPS redirect, but no ACME resolver runs.
`internal/localca` mints leaf certs from a host-local root CA into
`$DataDir/traefik/certs` (bind-mounted read-only into the Traefik container)
and lists them in a file-provider config (`outhaul-local-certs.yml`) that
Traefik hot-reloads; routes select certs by SNI, and the admin-host cert
(carrying the server's LAN IPs as SANs) is the default certificate. Certs
re-sync at boot, on domain changes, and on a 12-hour rotation ticker.
Mutually exclusive with ACME and tunnel mode. See `docs/LOCAL-CA.md`.

### Milestone 3 (done)

Private repos and auto-deploy on push — listed above as deferred — are now
implemented. Still deferred: databases-as-a-service, metrics, multi-server.

### Projects (done)

Apps are grouped into **projects** — Dokploy-style workspaces (a product, a
client) — via a `projects` table and an `apps.project_id` column. A `default`
project is created by migration and backfilled with existing apps, so app
creation never requires a project step first. Deliberate divergences from
Dokploy, argued in `docs/superpowers/specs/2026-07-04-projects-design.md`:
no organization layer, no environment layer yet (a seam, the
same retrofit path Dokploy took), and project deletion is guarded rather than
cascading — a project must be emptied of apps before it can be deleted, since
deleting an app tears down a live container. Deployments and webhooks never
see a project; apps remain the deployable unit. There is no DB-level FK on
`apps.project_id` (SQLite can't add a `NOT NULL` FK column without a table
rebuild); the store enforces the reference instead.

Projects also hold **shared environment variables** (Dokploy's model, design
in `docs/superpowers/specs/2026-07-04-project-env.md`): a per-project
dictionary (`project_env`, encrypted at rest like `app_env`, edited from a
Shared variables panel on the project page) that apps opt into by writing
`${{project.KEY}}` inside their own env values. The worker resolves
references at deploy time in both pipelines (`core.ResolveEnv`): nothing is
injected unreferenced, a reference to an undefined shared variable fails the
deploy (never ship a literal placeholder), and a value that pulled in a
secret shared variable is treated as secret — kept out of the nixpacks build
env. Resolution is one level deep; changes apply on each app's next deploy.

### Docker Compose apps + watch paths (done)

Apps now carry a **kind** — `nixpacks` (the default; everything above) or
`compose` — chosen at creation. A compose app's repo ships a
`docker-compose.yml` (path configurable) and deploys as a whole stack by
shelling out to `docker compose` (v2 plugin, a new host requirement for
compose apps only) behind a `compose.Runner` interface with a fake, mirroring
the Nixpacks builder. The pipeline maps onto the same state machine:
`building` = clone + write `.env` (all env vars, for `${VAR}` interpolation,
Dokploy's layout) + `compose build`; `deploying` = `compose up -d --wait`
with the health timeout as the gate. **No blue-green for stacks** — compose
recreates containers in place (Dokploy behaves the same); the single-app
cutover is unchanged. Exposing a stack is opt-in and multi-domain (Dokploy's
model): every app, whatever its kind, has any number of rows in a single
`domains` table (`core.Domain`: host, optional compose service, container
port, optional path + internal-path rewrite, per-row TLS toggle), managed
from a Domains panel on the app page; `apps.domain` is an auto-maintained
"primary" mirror of the first row (by host, path) that list views read. For
compose apps each row routes one host (optionally scoped to a path) to one
service's container port. The pipeline layers a generated `outhaul.override.yml` over the
user's file (never rewriting it), attaching each published service to the
shared network and giving it one Traefik router per domain (named
`outhaul-<app>-d<domainID>`, unique and stable) plus `traefik.docker.network`.
Domain edits apply on the next deploy, when the override is regenerated.
Lifecycle is label-based (`docker compose -p outhaul-<name> stop|restart|down`)
so stop/restart/delete need no retained checkout; deletion keeps named
volumes. Raw pasted-YAML compose and Swarm mode are deferred (seams in
`docs/superpowers/specs/2026-07-04-compose-design.md`; multi-domain design in
`2026-07-04-compose-multidomain.md`).

**Watch paths** control *when* a push redeploys, for both kinds: per-app glob
patterns (`*`/`?` within a segment, `**` across, `[seq]`; a small built-in
matcher, no dependency) tested against the changed files a push webhook
reports. No patterns = every push to the branch deploys (unchanged default);
with patterns, a push that touches no matching file is skipped. A payload
carrying no file info fails open and deploys — not knowing what changed must
never silently drop a release (Dokploy crashes on that case; issue #4081).

### Runtime container logs (done)

The app page live-tails the *running* containers' stdout+stderr — Dokploy's
log viewer, adapted to the house SSE mechanism (design in
`docs/superpowers/specs/2026-07-04-runtime-logs.md`). Unlike build logs there
is no broker or history: the Docker daemon is the log store, so
`GET /apps/{id}/logs` opens its own follow stream per request
(`docker.Client.ContainerLogs`, which strips Docker's multiplexing framing),
replays a whitelisted tail (100/500/1000/5000 lines) and follows until the
container stops or the browser disconnects. Logs are per-container, as in
Dokploy: nixpacks apps tail their single container, compose apps pick one
service from a selector (resolved via compose labels). A stopped container
still serves its logs — post-mortem debugging is the point. Failures
("deploy first", unknown service) travel as in-stream `err` events because
EventSource clients can't read non-200 bodies. Search, time-range filters,
log-level parsing, ANSI rendering, and download are deliberately deferred.

### Live app metrics (done)

The app page's Metrics panel shows live CPU, memory, network I/O, and uptime
for the app's running containers — Dokploy's container monitoring, minus its
metrics store (design in `docs/superpowers/specs/2026-07-04-live-metrics.md`).
Dokploy polls the Docker stats API on a refresh interval and persists samples
for graphs and alerts; Outhaul keeps the data source and the poll model but
skips persistence entirely — the browser polls `GET /apps/{id}/stats` every
5s while the page is open, and each poll takes one one-shot
`docker.Client.ContainerStats` sample per container (the daemon primes CPU%
internally, so no state is kept between polls). Values match `docker stats`
semantics: CPU% where 100 = one core, memory usage minus reclaimable page
cache, cumulative network totals. Compose stacks aggregate across their
running containers — CPU/memory/network sum, memory limit is the max (an
unlimited container reports the host total; summing would double-count it),
uptime is the longest-running container's. The endpoint returns pre-formatted
display strings so formatting stays in testable Go. History, graphs,
threshold alerts, and host-level metrics are deliberately deferred.

### Rollback (done)

Every deployment row on the app page (and the deployment detail page) offers
**Rollback** once it has a built image — Dokploy's registry-based rollbacks
without the registry (design in `docs/superpowers/specs/2026-07-04-rollback.md`).
Dokploy tags and pushes each deploy's image to a configured registry and links
the deployment record to the tag; Outhaul already tags every nixpacks build
`outhaul/<app>:<depID>` and records it on the row, so the rollback material is
on the host — single-server means a registry buys nothing. Image retention
(below) bounds how far back that material goes: the newest `OUTHAUL_IMAGE_KEEP`
images per app stay rollback-able, older rows show "image pruned" instead of
the button. A rollback is an ordinary deployment enqueued with the source's
image and `rollback_of` pre-set (`POST /deployments/{id}/rollback`); the
pipeline sees the pre-set image and skips clone+build, then shares everything
downstream — health-gated blue-green cutover, cancel, crash recovery, per-app
serialization. Only the image is rolled back: env vars, domain, and routing
are the app's *current* settings (Dokploy snapshots config per deploy; one
state model is worth the divergence, and the deploy log says which image was
reused). Compose stacks can't roll back — `compose build` leaves no
per-deployment image handle — matching Dokploy's own limitation, and the
existing Deploy button is the "redeploy" (rebuild the branch head,
health-gated). Dokploy's Swarm-based auto-rollback has no equivalent because
it isn't needed: a failed deploy never touches the live container. Per-deploy
config snapshots are a deliberate seam.

### Databases as a service (done)

Projects can hold managed **databases** — PostgreSQL, MySQL, or Redis — next
to their apps (design in `docs/superpowers/specs/2026-07-04-databases.md`).
This is Dokploy's databases feature trimmed to Outhaul's shape: one form field
set (name + engine + optional image + optional external port) instead of five
credential fields, with the user/database name defaulting to the database's
name and the password always generated server-side (stored encrypted, same
secretbox scheme as env values). Each database is a plain container named
`outhaul-db-<name>` on the shared network, so apps connect internally by
hostname (`postgres://user:pass@outhaul-db-shop:5432/shop`); the database page
shows the ready-to-paste URL and nothing is auto-injected — wiring it into
apps is a copy-paste into project shared env (`${{project.KEY}}`), which is
also Dokploy's model. An optional **external port** publishes the engine's
port on the host for outside access — raw TCP publish rather than Traefik,
which is HTTP-only (Dokploy bypasses its proxy here too).

Provisioning (pull → create → start) runs in a background goroutine owned by
`internal/dbaas.Manager` — the databases counterpart of the deploy worker; the
server calls it through a small interface and never creates containers
itself. The row's stored status (`creating → running/failed`) exists only
because "being created" and "failed to create" aren't observable from Docker;
everything else derives from the container, which carries
`restart: unless-stopped` so Docker owns reboots (no Swarm, no HA — matching
the rest of Outhaul). Data lives in a bind mount under
`<data-dir>/databases/<name>` rather than a named volume, keeping all state
rsync-able in one directory; because of that, reprovisioning (retry after a
failed pull, or applying a changed external port) can simply remove and
recreate the container. Rows stuck in `creating` after a binary restart are
recovered as failed on boot, like interrupted deployments. Deleting a
database removes container, data directory, and row — the confirm dialog says
so. Scheduled S3 backups and restore are done (sections below). Deliberate
seams: more engines (a table row each), image upgrades, and a database
metrics panel.

### Scheduled backups to S3-compatible storage (done)

Operators register **destinations** — S3-compatible buckets (AWS, MinIO, R2,
B2, Wasabi, …) — once on the settings page, then attach **backup schedules**
to databases and compose apps: a 5-field cron expression, a key prefix, and a
retention count (design in `docs/superpowers/specs/2026-07-04-backups.md`).
This is Dokploy's backups model with two deliberate substitutions. First, no
rclone: Dokploy shells out to it for transfers, but Outhaul's S3 surface is
three calls (put, list, delete), so `internal/blobstore` implements them
directly with stdlib SigV4 signing — verified against AWS's published test
vector — the same house call as the hand-rolled GitHub App JWT. Path-style
addressing always; single-PUT uploads cap one archive at 5 GB (multipart is a
seam). Second, no cron library: `internal/cron` is a ~100-line 5-field parser
(vixie dom/dow OR-semantics) and the `internal/backup` manager just ticks
once a minute and runs whatever matches, in goroutines with a per-backup
in-flight guard.

Database backups run the engine's own tool **inside the database container**
via docker exec (`pg_dump -Fc --no-acl --no-owner`, `mysqldump
--single-transaction` — Dokploy's commands; the tools ship in the official
images so the host needs nothing), gzipped in Go, staged under the work dir,
then uploaded to `<prefix>/<name>/<timestamp>`. Redis is excluded, as in
Dokploy — no dump tooling; it's cache-shaped. App backups are Dokploy's
volume-backups feature: each **named volume** of a compose stack (found by
its compose-project label) is tarred by a transient `busybox` container and
uploaded as its own object; bind mounts aren't covered, and nixpacks apps are
excluded honestly — Outhaul gives them no volumes, so there is nothing to
back up. After a successful run, retention prunes each directory to the
newest N objects (timestamps sort lexicographically). Every run lands in a
history table (capped at 20 rows per schedule) shown on the target's page
next to Run-now/pause/remove; destinations have a Test button that writes and
deletes a probe object. Deliberate seams: multipart uploads,
stop-during-tar consistency locks, non-S3 destinations.

### Backup restore (done)

Each backup schedule has a **Restore** page (`/backups/{id}/restore`, design
in `docs/superpowers/specs/2026-07-05-backup-restore.md`) listing the
archives under the schedule's own bucket directory, newest first — restore is
deliberately scoped to *what this schedule backed up*, where Dokploy offers
free-text bucket paths and target database names to mistype. The transfer is
Dokploy's restore pipeline without the rclone: the archive is staged to the
work dir first (a network blip must not leave a half-restored database), then
gunzipped in Go and streamed into the engine's own tool inside the running
database container over docker exec stdin — `pg_restore -O --clean
--if-exists` for postgres (our dumps are `pg_dump -Fc`, exactly what it
expects), `mysql` for mysql (our dumps carry no `USE` statement, so they
always land in the named database — Dokploy's issue #3436 can't happen with
our own archives). Compose volume archives name their volume in the key;
restoring one stops the stack's running containers, empties the volume, untars
the archive into it with the same busybox helper backups use (volume mounted
rw, staged archive bind-mounted read-only), and restarts what was running —
best-effort even when the untar failed, because a broken volume with the
stack down is strictly worse. The volume must already exist; restore never
creates one. Restores share the schedule's in-flight guard (never overlapping
its backups) and land in the same run history with a `restore` badge.
Deliberate seams: cross-target restore (different database/volume/server),
upload-a-local-dump, PITR/incremental, automatic pre-restore safety backup
(the confirm dialog tells the operator to Run now first).

### Azure Blob destinations, state backups and restore (done)

A third destination kind, `azure`, is one row owned by the environment:
`OUTHAUL_BACKUP_AZURE_ACCOUNT` and `..._CONTAINER`, kept in step by
`SyncAzureDestination`. It has no secret. A process-wide managed-identity token
source (`internal/blobstore/imds.go`) feeds the hand-rolled Azure Blob client
(`azure.go`): 8 MiB blocks, per-request deadlines, a 60-second stall check,
two retries, and one token refresh after a 401. No SDK, as for S3. The row
can't be removed on Settings while the settings are set.

The same manager copies Outhaul's own database (`Store.Snapshot`: `VACUUM
INTO` plus session stripping) to `<prefix>/_outhaul-state/<stamp>.db.gz` on
`OUTHAUL_STATE_BACKUP_SCHEDULE`, with retention. An install with no account
uploads nothing, so a freshly rebuilt host can't become "latest".

`outhaul restore-state` puts a copy back on an empty install. It stages and
checks the file, migrates an older schema on the staged copy, proves the key by
opening every sealed value, strips sessions, writes a `state_restore` marker,
and swaps key first and database second, moving the old files to
`*.before-restore-<stamp>`. `serve` consumes the marker with a first-start pass
that marks missing images pruned, re-provisions `running` databases empty, and
queues for live apps with no container the same deploy a protection change
would (ordinary apps before previews). See `docs/STATE-BACKUP.md`.

### Dockerfile builds (done)

A third app kind, `dockerfile`, deploys repos that carry their own Dockerfile
— because Nixpacks guesses wrong or the image is already dialed in (design in
`docs/superpowers/specs/2026-07-05-dockerfile-builds.md`, grounded in
Dokploy's `dockerfile` build type). It is *only* a build-strategy swap: the
app runs the exact same single-container pipeline as nixpacks apps, so
blue-green cutover, `$PORT` routing, health gating, rollback, image
retention, logs, metrics, and lifecycle all come for free with no new
branches. The worker holds one `builder.Builder` per single-container kind
(`deploy.Builders`) and the pipeline picks by `app.Kind`; the Dockerfile
strategy shells out to `docker build <ctx> --file <ctx>/<path> --tag
outhaul/<app>:<depID>` exactly like the Nixpacks strategy shells out to
`nixpacks`, with a pre-flight check that names the missing Dockerfile before
Docker prints its own noise. The per-app `dockerfile_path` (default
`Dockerfile`, validated relative like the compose path) is set on the create
form and editable in deploy settings. The build context is always the repo
root — with `--file` pointing anywhere, `COPY` paths keep working and a
monorepo Dockerfile can reference any file; a narrower context is a
performance knob, not a correctness one. Build-time env (the same non-secret
vars + `PORT` Nixpacks gets) is passed as `--build-arg`s; consuming one is
opt-in via `ARG`. Deliberate seams: context override, `--target` build
stage, `--no-cache`, BuildKit `--secret` mounts, buildpacks/static builds,
and Dockerfile autodetection at create time.

### One-click templates (done)

`internal/catalog` is a built-in gallery of popular open-source apps (Uptime
Kuma, Grafana, Umami, n8n, Vaultwarden, PocketBase, Ghost, WordPress, MinIO)
that deploy as compose stacks with one click (design in
`docs/superpowers/specs/2026-07-05-one-click-templates.md`, grounded in
Dokploy's `Dokploy/templates` blueprints and its template processors). Where
Dokploy fetches blueprints from GitHub at deploy time, Outhaul embeds the
curated catalog in the binary (`go:embed`): no network dependency, and every
release ships a catalog its own tests have rendered. Each template is a
compose file plus a `template.json` manifest — JSON, not Dokploy's TOML, so
no new dependency — declaring variables (Dokploy's helper syntax:
`${domain}`, `${password:24}`, `${base64:64}`, `${hash}`, `${uuid}`,
`${email}`, `${username}`), the domains to route (service + port, mapped to
`ComposeDomain` rows), and env vars with an explicit secret flag.

Deploying a template creates a normal compose app with no repo (`Source =
"template"`): the compose text is snapshotted into `apps.compose_raw` —
Dokploy's raw-compose source — and `runComposePipeline` writes the snapshot
into the work dir instead of cloning. Everything downstream (.env, the
domain override, `up --wait` health gating, runtime logs, metrics,
stop/restart/delete, volume backups) is the existing compose machinery,
unbranched. Generated domains use Dokploy's zero-DNS shape
`<app>-<hash>-<ip-dashed>.sslip.io` (server IP from `OUTHAUL_SERVER_IP` or
auto-detected via the outbound-UDP local-address trick). The zero-DNS
`sslip.io` shape stays the default; `OUTHAUL_DOMAIN_SUFFIX` replaces it, one
label under the suffix, and `${domain:<label>}` is the second name a manifest
needs. Generated credentials land in the app's ordinary env vars, encrypted at
rest and editable on the app page. The catalog test cross-checks each entry
both ways: every manifest env key must be consumed by its compose file, and
every `${VAR}` the compose file reads must be fed by the manifest. Deliberate
seams: file mounts, template upgrades, user-pasted compose, a remote
catalog URL, and the jwt/timestamp/randomPort helpers.

### Disk cleanup: image retention, dangling images, build cache (done)

Left alone, a PaaS host fills its disk: every nixpacks deploy keeps its
`outhaul/<app>:<depID>` tag forever (that is what makes registry-less rollback
work), compose rebuilds leave the old images dangling, BuildKit cache grows
without bound, and deleting an app never deleted its images. Dokploy's answer
is an opt-in daily `docker image prune -a --force` — indiscriminate, and
survivable for them only because their rollbacks pull from a registry.
Outhaul's rollbacks are local images, so `internal/prune` replaces the blanket
prune with **deterministic per-app retention** driven by the deployments
table (design in `docs/superpowers/specs/2026-07-04-image-cleanup.md`): keep
the newest `OUTHAUL_IMAGE_KEEP` (default 5, 0 disables) **distinct** tags per
app — distinct because rollback rows repeat older tags — plus anything an
in-flight deployment references and the live image. Removed tags flag
`image_pruned` on every row bearing them, which hides the Rollback button
(a muted "image pruned" explains why) and makes the rollback handler reject
stale requests; the `image` column keeps its value so history stays truthful.
Removal never uses `--force`: an image Docker refuses to delete (in use)
stays rollback-able and is retried by the next sweep.

Retention runs right after each successful nixpacks deploy (logged into the
deploy log) and in a daily 03:30 sweep (minute ticker + the in-house cron
parser, like backups). The sweep also **reconciles** the `outhaul/*`
namespace — any tag no unpruned row references is removed, which converges
after partial failures and cleans pre-retention installs; tags of in-flight
deployments are skipped to dodge the SetImage race — then prunes **dangling
images only** (the safe subset of Dokploy's cleanup: never touches tagged
images, so pulled `postgres:*`/`traefik:*` and compose job images survive),
prunes **build cache** unused for 7 days (recent cache keeps rebuilds fast),
and removes crash-leftover `work/dep-*` checkouts and day-old backup staging
temps. Deleting an app now also best-effort removes its recorded images
(nixpacks) or runs `compose down --rmi local` (compose); anything missed is
the next sweep's reconciliation. The deploy worker calls the pruner through a
one-method hook interface so `internal/prune` stays out of the pipeline's
dependency graph. Deliberate seams: per-app retention overrides, a disk-usage
gauge, a "prune now" button.

Design decisions from M3: private-repo access goes through **GitHub Apps**, set
up via GitHub's manifest flow (the operator submits a pre-filled manifest,
GitHub redirects back with a temporary code that is exchanged for the App's
credentials — no manual "create an app" form-filling). Outhaul creates
*private* Apps, and GitHub only installs a private App on the account that owns
it, so one App is one account: connecting a second account or an organization
means a second App. Each is stored as a **git source** — a generic
`git_sources` identity row plus a per-kind credential table — and read through
the `internal/gitsource` `Provider` interface, which has exactly one
implementation today. Apps carry `git_source_id`, so the create-app form offers
every account's repositories in one grouped list and the chosen repo also
chooses its credentials.

Every App posts to the same `/webhooks/github` path (GitHub does not allow
rewriting an installed App's hook URL), so a delivery is matched to its source
by the `X-GitHub-Hook-Installation-Target-ID` header and verified against only
that source's secret. Fan-out is scoped to the same source: two connected
accounts can each expose the same `owner/repo`, and a push for one must never
deploy the other's app.

Clones authenticate with a short-lived **installation access token** minted
from the source's private key, so no long-lived user PAT is ever stored. As a
fallback/general path, each app also gets a per-app **SSH deploy key**
(Ed25519, generated with `sshkey`, private half encrypted at rest the same way
as other secrets) that can be added to a repo directly. Push notifications
arrive via a **generic per-app webhook** (`internal/webhook`): a per-app HMAC
secret authenticates the payload with a constant-time comparison, and
`webhook.ParsePush` extracts
the pushed branch independent of the Git host's payload shape. Auto-deploy is
gated by two per-app settings — a target branch and an on/off toggle — so a
push only enqueues a deploy when both match; branch-mode apps ignore tag
pushes, and pushes to other branches no-op. `OUTHAUL_PUBLIC_URL` supplies the
externally reachable base URL the GitHub App manifest and webhook URLs are
built from; GitHub App setup is unavailable until it is configured.

### Push-to-deploy (done)

A fourth app source, alongside public/SSH/GitHub: Outhaul hosts the repo
itself. `internal/gitrepo` owns a bare repo per push app plus its
`post-receive` hook; `internal/gitssh` embeds an SSH server (default
`OUTHAUL_SSH_ADDR`, `:2222`, overridable live from Settings and persisted to
the `ssh_addr` setting; `off` opens no listener, and the stored setting is
ignored) that authenticates `git push` against registered
**push keys** — SHA256-fingerprinted SSH public keys, each owned by an
account and managed from its Account page — rather than per-app deploy keys,
since the repo is local. A push, fetch or clone is allowed only if the key owner's role can
change the app's project (a cold push counts as the default project), checked
at each push before anything is created. A push
runs the hook, which relays over a unix socket (`internal/githook`) to the
deploy worker so the build streams back into the pusher's terminal exactly
like a browser-triggered deploy; a cold push to a name with no existing app
auto-creates one first, detecting the build kind (nixpacks/Dockerfile/compose)
from the pushed tree and minting a `sslip.io` domain when the server IP is
known. With
`OUTHAUL_GIT_HTTP=on`, `internal/githttp` serves the same push, fetch and clone
over HTTPS on the admin host (`/git/<app>.git`), running `git receive-pack` and
`upload-pack` with `--stateless-rpc` and flushing each write so the build streams
into the terminal. It signs in with a **push token** only (HTTP Basic, hashed at
rest, always expiring; `docs/GIT-HTTP.md`), and `internal/pushauth` is the role
check both transports share. An app's page
shows its `ssh://git@<server>:<port>/<app>` remote, and the HTTPS remote when it
is on, with the `git remote add` / `git push` incantation once it exists.

### Tag deploys (done)

An app's `deploy_trigger` is `branch` (the default) or `tag`. A tag-mode app
deploys new tags that match its `tag_pattern` (a glob, default `v*`), and
`tag_prereleases` decides whether versions like `v1.5.0-rc.1` count. Webhooks,
`git push` and the Deploy button all take this path; the branch and watch
paths are ignored in tag mode.

The decision is a high-water rule: a tag deploys only if its version is newer
than every tag that is live or in flight for the current pattern. It lives in
`internal/tagdeploy` and all three sources share it through
`store.EnqueueTagDeployment`, which reads the in-play tags and enqueues inside
one transaction. When the worker claims a tag deployment it re-checks the
deployment's tag against the live deployment's tag, using the app's current
pattern and pre-release setting, and a deployment that is no longer newer ends
as `cancelled`. It does not re-check the trigger: a tag deployment queued
before the app switched back to branch mode still builds. A Deploy click in
tag mode resolves the newest matching tag with `git ls-remote`, then builds
that tag by its full ref. Each deployment records its tag (`deployments.tag`),
shown in the history and on its page. A skipped tag is not stored: the reason
shows in the process log and in the webhook response body (status 200), and
`git push` prints a `→ … so no deploy` line and exits 0. Template apps and preview children cannot
use tag mode; a tag-mode app's previews still follow the PR head. The design
is in `docs/superpowers/specs/2026-10-26-tag-deploys-design.md`.

### Updating Outhaul (done)

`OUTHAUL_UPDATES` decides what Settings → Updates, the background check and the
root updater do. It has two values, `main` and `off`.

- **`main`** (the default) is today's behaviour: the panel compares the
  running commit with the newest commit on `main` and updates on a click,
  `internal/update.Checker` asks GitHub every six hours, and `deploy/update.sh`
  fetches and builds the newest `main` after Outhaul creates the request file.
- **`off`** shows the running commit and version with no Update button, no
  Check now and no last result. The update and check routes answer 404, the
  navigation badge never appears, and no background check starts. The installer
  disables `outhaul-update.path` to match, and the updater itself removes the
  request and changes nothing; either guard alone is enough, and a value the
  updater does not know is treated as `off`. A server that is off is upgraded
  by re-running the installer with a newer `--ref`.

The installer takes `--ref` (a tag, branch or full commit) and `--updates`, so
an unattended run can pin both the version and the mode. `releases` is not
built: `Config.Validate` refuses it until it is.

### Protected routes (done)

A domain row can require sign-in (`domains.protected`, migration 0028), so an
app gets Outhaul's sign-in, password or SSO, in front of it and the signed-in
person's name in `X-Outhaul-User`. Everyone who can sign in to Outhaul gets
through, with or without a role: there is one group per server. The user guide
is `docs/PROTECTED-ROUTES.md`; the design is in
`docs/superpowers/specs/2026-11-02-sso-roles-protected-routes-design.md`.

**Labels.** `traefik.RouteLabels` gives a protected row a forward-auth
middleware, defined in the row's own labels and first on its HTTP and HTTPS
routers, that calls `GET /gate/check` on the admin port as
`host.docker.internal` (`config.GateAddress`) and copies `X-Outhaul-User` from
the answer. Every open row gets a headers middleware that removes that header
instead. The gate is never defined in the file provider: Traefik drops a router
that names a middleware the file provider doesn't define, and its requests fall
to an open router. On a TLS server a protected row is served over HTTPS whatever
its own TLS flag. A protected row's headers middleware also sets
`CDN-Cache-Control` and `Cloudflare-CDN-Cache-Control` to `no-store` on its
responses. Every rule, open or protected, ends in a `!PathRegexp` term that
refuses a path with a `..` segment in any spelling (`traefik.Rule`), and every
router names its priority: the length of its rule without that term, which is
Traefik's default for the rules written before it, so old and new containers
on one host still order by path. Code that matches a container's router to a
row compares the address in its rule (`traefik.RuleAddress`), never the rule
string.

**The flow.** A cookie on Outhaul's host never reaches an app, so each app host
gets its own cookie through a one-time code:

1. Traefik asks `/gate/check` (`internal/server/gate.go`) about every request,
   with `X-Forwarded-Host`, `-Uri` and `-Method` and the visitor's cookies. A
   route cookie (`__Host-outhaul_route`) that is live for exactly that host gets
   200 and the person's name.
2. Otherwise a browser page load (a `GET` or `HEAD` that accepts `text/html`) is
   redirected to `/gate/start` on the public URL, with the address it asked for
   and the SHA-256 of a short-lived pending cookie the gate sets on the app's
   host. Anything else gets 401.
3. `/gate/start` (`gate_signin.go`) goes on only if the row Traefik would pick
   for that address (the longest matching path on the host) is protected. The
   person signs in there with a password or SSO, which starts a gateway session
   in a cookie on the public URL's host; signing in to Outhaul itself starts one
   too. An SSO sign-in for a route creates no account.
4. Outhaul mints a one-time code (60 seconds, single use) for that host, tied to
   the browser's pending cookie, and sends the browser back with it in
   `__outhaul_code`.
5. The gate redeems the code only alongside that pending cookie, sets the route
   cookie on that host, and redirects to the address without the code, as an
   absolute `https://` URL.

Gateway and route sessions last 8 hours, and a route session ends with its
gateway session: sign-out (`/gate/sign-out` or `/logout`), removing the
account, changing or resetting a password, and (for SSO sign-ins) changing the
SSO settings all end them. Tokens and
codes are stored only as SHA-256 (`internal/store/gate.go`). When the store
fails the gate answers 503, never a pass. When Outhaul is down, Traefik answers
500 on protected rows and open rows are untouched.

**Applying a change.** Traefik learns a row's protection only from container
labels, so a save that changes what sign-in covers queues a deploy at once
(`internal/server/protection.go`): the serving image again, as a rollback, when
it can; otherwise a normal deploy of the latest code, which the dialog names
first. Restart deploys instead when the labels and the rows disagree. Previews
take their protection from the parent's rows (`previewmgr.mintDomains`), and a
parent save that requires sign-in protects and redeploys its existing previews.

**Status from labels.** The Access column on the app page and the Domains page
reads the running containers' labels (`traefik.RowHasGate`), not the stored
flag, so it shows what Traefik is doing. A row's router counts only on the row's
own address, and a protected row is "Not protected yet" while any other running
managed container answers part of its address without the gate (`strayRoute`).

**One project per protected host.** A sign-in holds for a whole host, so only a
system admin can put a route on a host where another project's app requires
sign-in, or require sign-in where another project's app has a route
(`sharedHostRefused`).

`deploy/test/integration_gate.sh` checks the labels on a real Traefik with a
stub in place of Outhaul (not in CI). Its `--outhaul` mode uses a running
Outhaul instead, but hasn't been run against one yet, and the whole flow with a
real Outhaul and a real SSO provider hasn't been run end to end.


### SSO from configuration, and roles from groups (opt-in)

`OUTHAUL_SSO_ISSUER`, `OUTHAUL_SSO_CLIENT_ID` and
`OUTHAUL_SSO_CLIENT_SECRET_FILE` connect the provider without the Settings
page. The environment wins while it is set; stored settings are kept, unused.
The secret is read once at startup and never written to the database. A plain
`settings` record of the issuer and client ID last run with lets startup end
every SSO sign-in when they change, exactly as saving on Settings does.

`OUTHAUL_SSO_ROLE_GROUPS` maps the provider's groups to Outhaul's roles at each
sign-in to Outhaul. The highest mapped role wins. A mapped role always applies;
one that came from a group goes when no group maps any more; a hand-given role
lasts until the next sign-in for someone in a mapped group. Protected-route sign-ins neither create an
account nor change a role, and a password account's role is never touched. This
replaces the 2026-11-02 design's "taking roles or groups from the SSO provider"
non-goal, opt-in. See `docs/SSO.md`.

### Sign-in on new domains (opt-in)

With `OUTHAUL_PROTECT_NEW_DOMAINS`, every domain row Outhaul creates starts
protected: the dialog's switch starts on, the new-app form shows it, and a
template deploy, a first `git push` and a preview's whole-host row get it with
no switch to turn. The six places that write a row are named in
`docs/PROTECTED-ROUTES.md`. A row that can't require sign-in isn't created,
and `serve` refuses the setting where sign-in can't work (no
`OUTHAUL_PUBLIC_URL`, or neither HTTPS nor a tunnel;
`infraController.Disable` refuses to drop the tunnel when that would leave
neither). While it is on, `infraController.reconcile` treats protected routes as
present whatever the rows say, so Traefik maps the gate's host from startup.
r11

### Behind a TLS-terminating proxy (opt-in)

An install reached only through a CDN can turn on DNS-01 certificates and one
wildcard (`OUTHAUL_ACME_DNS_PROVIDER`, `OUTHAUL_ACME_DNS_ENV`,
`OUTHAUL_TLS_WILDCARD`), HTTPS only with no port 80 (`OUTHAUL_HTTP_PORT=off`),
a required request header (`OUTHAUL_REQUIRE_HEADER_NAME`,
`OUTHAUL_REQUIRE_HEADER_VALUE`), and an admin port only Traefik can reach
(`OUTHAUL_ADMIN_DIRECT=off`). Each is independent; the user guide is
`docs/BEHIND-A-PROXY.md`.

**One value for the settings.** `traefik.Routing` carries the server-wide
routing settings (`TLS`, `CertResolver`, `GateAddress`, `HTTPOff`, `Wildcard`,
the required header) from `config` to every writer of a router: `AppLabels`,
the Compose override, and the admin route. `traefik.RoutingFrom(cfg,
tunnelOn)` builds it, and the deploy worker builds the same value per deploy,
so a tunnel turns HTTPS routers off even when ACME is configured.

**The rule's three parts.** A router's rule is its address (`Host`, then
`PathPrefix` when the row has a path), the `!PathRegexp` traversal term, and
the `Header` term when one is required. `priority` stays the length of the
address alone. `traefik.RuleAddress` accepts an address, the address with the
traversal term, and that followed by one header term; a container labelled
under an earlier header value still has an address the pages can read. Code
matching a container's router to a row compares addresses, never rule strings.

**The stamp and the constraint.** When the header, `OUTHAUL_HTTP_PORT=off` or
the wildcard is set, every routed container also carries
`outhaul.ingress=<stamp>`, 12 hex characters of a hash of those settings.
While a header is required, Traefik's Docker provider runs with
`--providers.docker.constraints=Label(`outhaul.ingress`,`<stamp>`)`, so a
container labelled under other settings has no routes at all. No label carries
the stamp when none of the settings are set. At startup Outhaul redeploys the
running apps whose containers are stale (`server.RedeployStale`), reusing the
serving image where it can; Restart deploys instead of restarting a stale
container. If the image pull fails while a header is required, `EnsureProxy`
uses the local image or stops the old Traefik rather than leaving it serving
without the check.

**The admin listeners.** With `OUTHAUL_ADMIN_DIRECT=off`, Outhaul listens on
loopback and on the host's address on its Docker network, and maps Traefik's
`host.docker.internal` to that gateway instead of Docker's `host-gateway`.
`server.served` filters the containers Traefik is ignoring out of the Access
column, the Domains page and the "other app on this host" checks; the live
state and mismatch checks still see every container.

### Default domains under one suffix (opt-in)

With `OUTHAUL_DOMAIN_SUFFIX`, every name Outhaul generates is one label under
it, the shape a wildcard for `*.<suffix>` covers: a template's `${domain}` is
`<app>.<suffix>`, a preview `[<service>-]<app>-pr-<n>.<suffix>`, and a first
`git push` `<app>.<suffix>`. The exception is a preview base domain an app sets
itself, which still wins. Unset, nothing changes and `sslip.io` names are
generated as before. The user guide is `docs/SHARED-HOST.md`.

**One value for naming.** `core.Naming` carries the server's IP, the suffix and
the "only" flag, and every minter takes it (`catalog.Render`,
`core.Naming.PreviewHost`, the first push in `githook`, the new-app form and
`parseDomainForm`), so no name is built from a bare server IP. A manifest that
needs a second name writes `${domain:<label>}`.

**The rule is in the writing transaction.** `store.checkRouteFreeTx` refuses a
host outside the suffix with `ErrHostOutsideSuffix`, beside the reserved admin
host, so `AddDomain`, `CreateAppWithDomains` and a move in `UpdateDomain` all
check it. It refuses a system admin too, because the name is routed nowhere.
Nothing renames a row: one already outside is left in place, still editable in
place and deletable, and startup warns about each. The forms ask
`core.Naming.SuffixRefusal` first, so the page says why.

### Container guard rails (opt-in)

With `OUTHAUL_CONTAINER_POLICY=strict`, a Compose deploy is refused before
anything is built when its file asks for something that reaches the host or
another app. Unset, none of the below runs, and an install that doesn't set it
sees no extra `docker compose` call. The user guide is `docs/GUARD-RAILS.md`.

**The model reader.** `compose.Runner.Config` asks for the stack's normalised
configuration (`docker compose config --format json --no-env-resolution`), and
`compose.ReadModel` parses it with `compose.ParseModel` into `compose.Model`:
the project name, the services sorted by name (their image, restart policy and
labels), and the raw JSON of every key. `--no-env-resolution` arrived in Docker
Compose 2.35 and leaves an `env_file` reference's contents unexpanded; an older
Compose is refused with a message naming the version. The model holds the file
with its variables interpolated, so it lives in memory only and is never
logged. It is read only when a setting needs it (`needsModel`), so the default
install runs no extra command.

**The allow-list.** `compose.Check` walks the model against a `compose.Policy`.
Strict mode allows the top-level `name`, `services`, `volumes`, `networks`,
`secrets` and `configs` sections and any top-level `x-*` extension key; a
service key is allowed as written, allowed after a check (mounts, namespaces,
references, hooks, builds), refused by name with a reason, or refused because it
is not on the list at all. A top-level entry, service or option that fails
yields a `compose.Violation` of Where (`service "web"`), Option (`privileged`)
and Reason; no field quotes a value from the model except a refused path. The
deploy log prints every violation, and the deployment's reason is the first
plus a count. The catalog test `TestEveryTemplatePassesTheStrictPolicy` runs
every one-click template through the same check, so a template can't be offered
and then refused.

**Labels and images.** `Policy.RoutingLabels` refuses any service label that
begins `traefik.` or `outhaul.`, in any case and including one a `label_file:`
adds, because Docker copies a container's labels where Traefik reads them: a
`traefik.*` label would add a route Outhaul did not write. An image's own
labels reach its containers the same way, so a Compose stack pulls its images
and checks each one (`checkComposeImages`), and a single-container or fork
preview image is inspected after the build (`refuseRoutingLabels`).

**Environment and databases.** Under strict mode the Compose runner gets
`compose.RestrictedEnv`, so a file's `${NAME}` cannot read Outhaul's settings
or secrets; the stack's own `.env`, written beside the Compose file, still
supplies its variables. A managed database publishes no host port
(`dbaas.Manager.SetPolicy`), the database forms refuse one, and startup names
any row that still has one, since its mapping lasts until the container is next
replaced.

**Scope.** Strict mode covers Compose deploys, database ports and the
single-container image check. It doesn't inspect a Nixpacks or Dockerfile
build, and it doesn't apply to Outhaul's own Traefik and cloudflared
containers. It is guard rails for trusted people, not containment: apps still
share the Docker network. The earlier non-goal "Restricting Compose files or
separating apps on the Docker network"
(`2026-11-02-sso-roles-protected-routes-design.md`) no longer holds for its
first half, and only while strict mode is set.

### Resource limits (opt-in)

`OUTHAUL_DEFAULT_CPUS`, `OUTHAUL_DEFAULT_MEMORY` and `OUTHAUL_DEFAULT_PIDS` set
a per-container ceiling. Unset, every container specification is exactly what it
was before. The value rules are `core.ParseCPUs`, `core.ParseMemory` and the
`pids` parser in `config`, so the per-app form shows the same words as a
refused setting. A CPU default above this host's count with no
`OUTHAUL_DOCKER_HOST` stops `serve`: Docker would refuse every container.

`core.Limits` holds thousandths of a CPU, bytes and processes; a zero field
means none, and `Limits.Or(fallback)` fills each zero field from the fallback.
An app's effective limit is `app.Limits.Or(cfg.DefaultLimits)`, read by
`Worker.limits`: a preview stores none, so it reads its parent's at each
deploy. `docker.ContainerSpec` carries `NanoCPUs`, `Memory` and `PidsLimit` into
`HostConfig.Resources`, set only when one is non-zero.

| Container | Limit |
|---|---|
| A single-container app and its health-check container | the app's |
| A Compose service | the app's, for each resource the service didn't set (through the override) |
| A preview | its parent's |
| A database and the backup, restore and data-removal helpers | the server default |
| Traefik, cloudflared | none |
| A build step | none |

`compose.LimitExtras` reads `compose.Model` and returns only the resources a
service left unset; `compose.Override` writes them at the service level, or
inside an existing `deploy.resources.limits` block. A reservation above the
memory limit Outhaul would add fails the deployment in `building`, naming both
figures. In strict mode `Policy.Max` is the app's limit, and `Check` refuses a
service above it. A changed limit applies when the container is next created;
nothing redeploys at startup. The user guide is `docs/GUARD-RAILS.md`.

### Compose restart policy (opt-in)

With `OUTHAUL_COMPOSE_RESTART=unless-stopped`, a Compose deploy gives every
service that states no restart policy of its own one, so Docker brings the stack
back after a reboot the way it does apps and databases. Unset, no Compose deploy
reads the model for it, and the override is byte for byte what it was.

`compose.RestartExtras` reads `compose.Model` and returns `Extra.Restart` for
each service that gets the policy, plus every service it leaves alone with the
reason: one that sets `restart` (any value, `"no"` included) or
`deploy.restart_policy`, and one another service waits on with
`condition: service_completed_successfully` — restarted, it never completes and
the deploy times out. `compose.MergeExtras` folds that map into the limits
extras, and `compose.Override` writes `restart:` as the service block's first
key. A `depends_on` it cannot read fails the deployment in `building`, naming
the service and the option and no value. `needsModel` counts the setting, so
turning it on makes every Compose deploy read the file's model, hence Docker
Compose 2.35 or newer.

Two consequences are deliberate and documented. A run-once service that nothing
waits on runs again each time it exits, so the docs say to give it
`restart: "no"`. And a service with no healthcheck that exits at start stops
failing the deploy: `up` exits 0 and the service restarts in a loop, where
today it fails; a healthcheck still fails `up --wait`. The policy applies at a
stack's next deploy, nothing redeploys an existing stack, and
`deploy/outhaul.service` doesn't change: Docker owns reboots, and
`deploy/test/test_unit.sh` holds its ordering. The user guide is
`docs/SHARED-HOST.md`.

### Queue and concurrency semantics

The worker runs at most `core.MaxPipelines` (four) deployments at once. With
`OUTHAUL_MAX_CONCURRENT_BUILDS` set, a second semaphore, `buildSlots`, caps the
deployments that have to build; a rollback or any deployment arriving with an
image never takes one. `NextClaimable(canBuild)` offers, when no build slot is
free, only a deployment that already has an image and has no older queued
deployment of its own app — nothing jumps ahead within one app. A claimed
image deployment gives its slot straight back; a build holds it until the
deployment leaves `building`, which is when the slot is released, not when the
whole pipeline ends. A build that waits stays `queued` and its page says so.
The locked "Background jobs" line above is unchanged: the cap is opt-in and
counts only builds.

### Trusted proxies (opt-in)

`OUTHAUL_TRUSTED_PROXIES` (IP addresses and CIDRs, or `all`) makes Traefik
believe the forwarded headers of the proxies in front of it, so an app can see
the visitor's address. Unset, nothing changes. The user guide is the "Trusted
proxies" section of `docs/BEHIND-A-PROXY.md`.

**Opt-in, per entrypoint, all or nothing per address.** `proxySpec` gives every
entrypoint it declares (`web`, `websecure`, whichever exist) the same trust: a
peer whose address is in the list is trusted on all of them, and one that isn't
is trusted on none. There is no per-app or per-route trust.

**Flags and one file, never a label.** The setting lives in `ProxyConfig`
(`TrustedProxies`, `TrustAllProxies`), not in `traefik.Routing`. It adds
`forwardedheaders.trustedips` (or `.insecure=true` for `all`) and
`http.middlewares=outhaul-forwarded@file` to each entrypoint, turns on the file
provider, and `EnsureProxy` writes `outhaul-forwarded.yml`, a middleware that
blanks `X-Real-Ip`, `X-Forwarded-Uri`, `-Method` and `-Prefix`. No router label
and no ingress stamp changes, so no app redeploys; Traefik is recreated once, as
for any flag change. The file is written before Traefik is created and removed
only once a replacement has started, so a failed image pull leaves the file in
place and can't take every route down. The exception is a required header: an
old Traefik without the constraint must not keep serving, so it is replaced from
a local image or stopped, which fails closed. `all` is paired with the required
header, and `serve` warns when it isn't.

**The gate is untouched.** Its forward-auth keeps `trustforwardheader=false`, so
a client can't choose what it is told. The middleware sits on the entrypoint, not
on any router, and a missing file closes the entrypoint rather than opening a
route (see `AGENTS.md`).

`deploy/test/integration_gate.sh` checks the headers, the removed four, the gate
and the fail-closed case on a real Traefik (not in CI).
### A fixed network and Traefik address (opt-in)

An install can fix the shared network's subnet and Traefik's address
(`OUTHAUL_NETWORK_SUBNET`, `OUTHAUL_TRAEFIK_IP`) so a firewall rule can name
Traefik as the only container allowed to reach the host's metadata service.
Neither is set by default; the user guide is `docs/SHARED-HOST.md`.

**One rule for the subnet.** `docker.PlanSubnet` validates the CIDR (IPv4, `/28`
or larger, no host bits) and derives the gateway (the subnet's first address),
the fixed range (the rest of the lower half) and the dynamic range (the upper
half, as `IPRange`). `docker.NetworkFor` turns that into a `NetworkSpec`. The
gateway is given explicitly because Docker otherwise takes it from the range,
and the range keeps Docker from handing out a fixed address, for example while
Traefik is being replaced.

**Creating or refusing.** `real.EnsureNetwork` inspects the network first. With
no subnet in the spec an existing network is left alone, as before; a matching
subnet, gateway and range is nothing to do; any other values are a
`NetworkMismatchError` naming both. A missing network is created with the
subnet, gateway and range. Outhaul never removes or reconfigures a network that
containers are on, so a mismatch stops startup and the docs give the manual
move.

**Traefik's address.** `ContainerSpec.IPv4` sets `IPAMConfig.IPv4Address` on
the spec's first network, which for Traefik is the shared one.
`traefik.ProxyConfig` and `tunnel.ConnectorConfig` carry the subnet, and both
reach `EnsureNetwork` through `NetworkFor`. Before replacing Traefik,
`EnsureProxy` reads who is on the network and refuses with the holder's name if
another container has the address, so the old Traefik keeps running.
`hashConfig` includes the address only when one is set: an install that sets
neither sees no change and an upgrade recreates nothing, while setting the
address recreates Traefik once.

**Startup.** With a subnet set, `serve` runs `ensureFixedNetwork` before
anything else touches Docker. It refuses to start on an unreachable daemon, a
mismatching network or a create failure, and logs one line with the configured
and derived values (`fixedNetworkLine`). With no subnet set, startup warns and
carries on as before.

---

## Package layout

Single module `github.com/outhaul-dev/outhaul`.
`main.go` at the root; everything else under `internal/` so nothing is importable
by third parties. Dependencies point inward: `core` depends on nothing; `server`
and `deploy` wire the rest together.

```
outhaul/
  main.go                     # entrypoint: parse `serve`, wire deps, run, graceful shutdown
  ARCHITECTURE.md

  internal/
    sso/                      # OIDC sign-in: discovery, authorization code flow with PKCE, ID token verification (go-oidc)
    githttp/                  # git push, fetch and clone over HTTPS: the handler, the client address, the failed-attempt limiter
    pushauth/                 # the role check a push, fetch or clone needs, shared by the SSH and HTTPS transports
    seclog/                   # the security log: a row and a log line per sign-in, refusal and change, with a cap on floods
    config/                   # data dir resolution, env-var overrides, defaults
        config.go

    core/                     # PURE domain: no I/O, no deps. The testable heart.
        app.go                # App model
        database.go           # managed Database model (engine, credentials, lifecycle status)
        env.go                # EnvVar model + ResolveEnv (${{project.KEY}} references)
        project.go            # Project model (workspace grouping apps)
        deployment.go         # Deployment model, DeployStatus enum
        limits.go             # Limits (CPU, memory, processes), ParseCPUs/ParseMemory, MinMemory, MaxPipelines
        statemachine.go       # legal transitions, terminal/active predicates
        statemachine_test.go  # table-driven

    store/                    # SQLite persistence + the queue
        store.go              # open DB, WAL, pragmas, single-writer serialization
        migrate.go            # embedded migrations, run on startup
        migrations/*.sql
        apps.go               # App CRUD
        projects.go           # Project CRUD (guarded delete, app counts), project sharing
        project_env.go        # project-level shared env vars (encrypted at rest)
        databases.go          # managed-database CRUD (password encrypted at rest, recover-on-boot)
        backups.go            # S3 destinations (secret encrypted), backup schedules, run history
        deployments.go        # Deployment CRUD + queue ops (claim, recover-on-boot, rollbacks)
        domains.go            # domain rows, and which row Traefik would pick for a host and path
        gate.go               # protected routes: gateway sessions, route sessions, one-time codes (stored hashed)

    docker/                   # Docker behind an interface (fake for tests)
        client.go             # Client interface: PullImage, Create/Start/Stop/Remove, Inspect, EnsureNetwork
        real.go               # SDK-backed implementation
        fake.go               # in-memory fake for unit tests

    traefik/
        labels.go             # Labels(app) -> map[string]string   (PURE, table-driven tested); a protected row's gate, an open row's header strip
        routing.go            # Routing: the server-wide settings, the rule's address/traversal/header terms, the wildcard, the stamp and constraint
        labels_test.go
        proxy.go              # EnsureProxy(ctx, docker): create/adopt the Traefik container + network; its flags, ports, env and admin file-provider route

    builder/
        builder.go            # Builder interface: Build(ctx, BuildRequest) streaming logs -> image tag
        nixpacks.go           # shells out to `nixpacks build`; requires nixpacks on PATH at runtime
        dockerfile.go         # shells out to `docker build` for the repo's own Dockerfile

    compose/                  # docker compose stacks behind a Runner interface (fake for tests)
        compose.go            # Runner: Config/Pull/Build/Up (files) + Stop/Restart/Down (label-based, -p only)
        model.go              # Model: `docker compose config --format json` parsed for the checks
        policy.go             # Check: the strict allow-list, routing-label refusal and the app-limit comparison (the image check lives in deploy)
        limits.go             # LimitExtras: per-service limits for the resources a service doesn't set
        override.go           # Override: generated outhaul.override.yml publishing services on their domains
        fake.go               # in-memory fake for unit tests

    catalog/                  # built-in one-click template gallery (go:embed)
        catalog.go            # load + validate embedded templates (compose + template.json manifest)
        expand.go             # variable engine: ${domain}/${password:n}/... helpers + references
        ip.go                 # outbound-IP detection for generated sslip.io domains
        templates/*/          # one dir per template: docker-compose.yml + template.json

    logstream/               # in-memory pub/sub broker: build/deploy log lines -> SSE subscribers
        broker.go

    sshkey/                   # per-app Ed25519 deploy keypair generation
        keygen.go             # Generate: private key encrypted at rest, public key for the repo host

    webhook/                  # generic push-webhook parsing + HMAC signature verification
        parse.go              # ParsePush: extract repo + branch + changed files from a push payload
        match.go              # watch-path glob matching (*, **, ?, [seq]) against changed files
        verify.go             # constant-time signature check against the per-app secret

    github/                   # GitHub App: manifest flow, JWT, installation-token client
        manifest.go           # BuildManifest: pre-filled App-creation manifest JSON
        jwt.go                # AppJWT: RS256 App JWT (stdlib crypto, no external deps)
        client.go             # Client interface: exchange manifest code, mint installation tokens
        real.go               # HTTP-backed implementation
        fake.go               # in-memory fake for unit tests

    dbaas/                    # managed database containers (databases-as-a-service)
        engines.go            # engine table: images, ports, env/credentials, connection URLs
        manager.go            # provision/start/stop/remove; the server's Databases interface

    cron/                     # 5-field cron expression parsing + minute matching (no deps)
        cron.go

    tagdeploy/                # tag-deploy policy: version parsing, high-water rule (pure, no deps)
        version.go
        policy.go

    blobstore/                # S3-compatible object storage via stdlib SigV4 (no SDK)
        blobstore.go          # Client interface (Put/List/Delete), path-style requests, Probe
        sigv4.go              # AWS Signature V4 signing, tested against the AWS test vector

    backup/                   # the backup scheduler/executor
        manager.go            # minute ticker -> cron match -> dump/tar -> upload -> prune

    prune/                    # disk cleanup: per-app image retention + daily sweep
        pruner.go             # retention window, orphan reconciliation, dangling/build-cache prunes

    deploy/                   # the worker/orchestrator — drives the state machine
        worker.go             # dispatcher loop: claim queued work, per-app serialization, concurrency across apps
        pipeline.go           # one single-container deployment (nixpacks/dockerfile): clone -> build -> start -> health -> running
        pipeline_compose.go   # one compose deployment: clone (or template snapshot) -> .env/override -> compose build -> up --wait
        git.go                # clone a repo (public, SSH deploy key, or GitHub App installation token)

    server/
        server.go             # http.ServeMux, route table, middleware, graceful Shutdown
        auth.go               # argon2id, session cookies, first-boot setup token
        sso_settings.go       # SSO panel: save/remove settings, cached provider discovery
        sso_login.go          # SSO sign-in: start and callback, the flow cookie
        access.go             # per-route access levels and the guard that checks role and project
        routes.go             # the route table: every route states its access level
        users.go              # Users page: accounts, roles, setup links
        account.go            # Account page: your own password and push keys
        gate.go               # protected routes: /gate/check, Traefik's forward-auth call for every request to a protected row
        gate_signin.go        # protected routes: sign-in and sign-out on the public URL, one-time codes back to the app's host
        protection.go         # the "Require sign-in" switch: when it's available, the redeploy that applies it, the Access column
        ingress.go            # startup redeploy of containers labelled under earlier routing settings; what Traefik actually serves
        handlers.go           # apps list/create, deploy trigger, deployment detail, domain rows
        limits.go             # the per-app Limits panel data and its route
        catalog.go            # template gallery + one-click deploy-from-template
        databases.go          # managed-database pages: cross-project list, create, detail, lifecycle, settings
        backups.go            # backup schedules + destinations (create/test/delete, run-now)
        sse.go                # SSE handlers: build logs (logstream broker) + runtime container logs (docker follow)
        stats.go              # live app metrics: aggregated docker-stats snapshot, polled by the app page
        templates/*.tmpl      # html/template, embedded
        static/*              # CSS (from the design system), embedded
        embed.go              # embed.FS for templates + static
```

### Boundaries and testing seams

- **`core` is pure and has no imports** from other Outhaul packages or I/O. The
  state machine and its tests live here. This is what "get the state machine
  right first" means concretely.
- **Docker is an interface** (`docker.Client`) with a real SDK impl and an
  in-memory `fake`. Unit tests use the fake; no test touches a real Docker
  daemon. An integration build tag can exercise the real client later.
- **Traefik label generation is a pure function** (`traefik.Labels`) tested
  table-driven, independent of any running container. The protected-route
  labels are also checked on a real Traefik by `deploy/test/integration_gate.sh`,
  which CI doesn't run.
- **`Builder` is an interface.** Nixpacks and the Dockerfile strategy are the
  two implementations; the pipeline picks by app kind and depends only on the
  interface, so buildpack strategies slot in without touching the worker.
- **`logstream.Broker`** decouples the pipeline (producer) from SSE handlers
  (consumers). The pipeline never knows about HTTP; the server never knows about
  the build.

---

## Deployment state machine

A `Deployment` is one deploy attempt for an app. The `deployments` table is also
the job queue. Status is the single source of truth for where an attempt is.

### States

| Status       | Kind     | Meaning                                                        |
|--------------|----------|----------------------------------------------------------------|
| `queued`     | active   | Accepted, waiting for a worker slot for its app.               |
| `building`   | active   | Worker owns it: cloning the repo and building the image.       |
| `deploying`  | active   | Image built; creating/starting the container with Traefik labels. |
| `running`    | terminal | Container started and healthy. This attempt is the live one.   |
| `failed`     | terminal | Clone/build/start error, or crash-recovery on restart.         |
| `cancelled`  | terminal | Operator cancelled before the container went live.             |
| `superseded` | terminal | Was `running`, then a newer deploy took its place (container already removed at cutover). |

"active" = a worker may be operating on it. "terminal" = settled; the one
exception is `running --> superseded`, when a newer deploy retires it.

### Transitions

```mermaid
stateDiagram-v2
    [*] --> queued : operator clicks Deploy

    queued    --> building   : worker claims (app free)
    queued    --> cancelled  : operator cancels

    building  --> deploying  : image built OK
    building  --> failed     : clone/build error
    building  --> cancelled  : operator cancels

    deploying --> running    : container up + healthy
    deploying --> failed     : container failed to start

    running    --> superseded : a newer deploy takes over
    running    --> [*]
    superseded --> [*]
    failed     --> [*]
    cancelled  --> [*]
```

ASCII fallback (same truth as the diagram):

```
                 +------------ cancel -----------+------------ cancel ----------+
                 v                                |                             |
   Deploy --> queued --claim--> building --built--> deploying --healthy--> running --newer deploy--> superseded
                 |                  |                    |                  (terminal)              (terminal)
              cancel             err|                 err|
                 |                  v                    v
                 +--------------> failed <---------------+ (terminal)
                 |
                 +--------------> cancelled (terminal)
```

### Legal-transition table (drives `core.statemachine_test.go`)

| From \ To     | queued | building | deploying | running | failed | cancelled | superseded |
|---------------|:------:|:--------:|:---------:|:-------:|:------:|:---------:|:----------:|
| **queued**    |   –    |    ✓     |     ✗     |    ✗    |   ✗    |     ✓     |     ✗      |
| **building**  |   ✗    |    –     |     ✓     |    ✗    |   ✓    |     ✓     |     ✗      |
| **deploying** |   ✗    |    ✗     |     –     |    ✓    |   ✓    |     ✗     |     ✗      |
| **running**   |   ✗    |    ✗     |     ✗     |    –    |   ✗    |     ✗     |     ✓      |
| **failed**    |   ✗    |    ✗     |     ✗     |    ✗    |   –    |     ✗     |     ✗      |
| **cancelled** |   ✗    |    ✗     |     ✗     |    ✗    |   ✗    |     –     |     ✗      |
| **superseded**|   ✗    |    ✗     |     ✗     |    ✗    |   ✗    |     ✗     |     –      |

### Design decisions (my latitude, not locked — push back if you disagree)

1. **Cancellation is allowed only in `queued` and `building`.** Once we are
   `deploying` (mutating live container/Traefik state), we run to `running` or
   `failed` rather than tearing down mid-flight. Simpler and avoids a partial
   proxy state. Cancelling `building` signals the pipeline's `context` and marks
   the row `cancelled`.
2. **`running` is terminal for the attempt; supersession is not modelled in M1.**
   A new deploy creates a new `Deployment` row. The App points at its current
   live deployment; older `running` rows simply become history. A `superseded`
   status is a later seam, not M1.
3. **Crash recovery.** On startup, any deployment left in `building` or
   `deploying` (a process died mid-flight) is marked `failed` with reason
   `"interrupted by restart"`. Rows in `queued` are safe and are left to be
   picked up by the worker.
4. **Graceful shutdown.** On SIGINT/SIGTERM: stop accepting new HTTP, cancel the
   worker context. The in-flight deployment's pipeline context is cancelled; the
   worker marks it `failed` ("server shutting down") before exit. Combined with
   (3), no attempt is ever orphaned in an active state.

### Queue & concurrency semantics

- **Claim is atomic:** `UPDATE deployments SET status='building', started_at=? 
  WHERE id=? AND status='queued'`. If it affects 0 rows, another worker/loop won
  the race; skip.
- **Per-app serialization:** the dispatcher tracks the set of apps with an active
  (`building`/`deploying`) deployment. It never claims a second deployment for an
  app already active. Different apps proceed concurrently up to a worker cap.
- **SQLite writes are serialized** through the store (single writer + WAL +
  `busy_timeout`) so the pure-Go driver never trips on concurrent writers.
- **Ordering:** oldest `queued` first (`created_at`), so a rapid double-click
  deploys in submission order.

---

## Request → deploy data flow (M1 happy path)

```
Browser                 server            store            deploy.worker         docker / traefik / nixpacks
  |  POST /apps/{id}/deploy |               |                    |                         |
  |------------------------>| insert Deployment(queued)          |                         |
  |  302 -> deployment page | ------------> |                    |                         |
  |                         |               |  notify -----------> claim (queued->building)|
  |  GET /deployments/{id}/logs (SSE)       |                    |  git clone (public)     |
  |<==== log lines (logstream broker) ======|<------------------ |  nixpacks build ------->| image
  |                         |               |     building->deploying                      |
  |                         |               |                    |  create+start container-> (traefik labels)
  |                         |               |     deploying->running                       |
  |<==== "deployed" event ==|               |                    |                         |
  |                         |               |                    |   app now reachable on its domain via Traefik
```

## Runtime dependencies

- Docker daemon reachable at the local socket (`/var/run/docker.sock`).
- `nixpacks` on `PATH` (the default build strategy); the `docker` CLI for
  Dockerfile apps (`docker build`) and compose stacks. Absence is surfaced as
  a clear deploy failure, not a crash.
- Traefik image pullable; Outhaul creates the proxy container and a shared
  `outhaul` Docker network that app containers join.
