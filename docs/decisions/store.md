# Store decisions

The store is where AutoDoc keeps every workspace, its index (documents, chunks, links and vectors),
its settings and its secrets: one SQLite file by default, with PostgreSQL for the server component
and for a workspace's Postgres destination. This page records the decisions that shape it and what
each one means in the code. The scripts themselves are described in
[the store's schema](../ops/schema-scripts.md).

## A PostgreSQL engine for the store

The store's migration scripts come in one directory per engine, `sqlite/` and `postgres/`, with the
same script names. `postgres/000001` creates in one script the schema that SQLite's 000001 to
000025 leave, so `postgres/000002` to `000025` are comments. From 000026 on, every script ships for
both engines, or as a comment on the engine it has no work on, saying why.

- The translation: integer keys become `bigint` identities, `BLOB` becomes `bytea`, text is
  `COLLATE "C"` (byte order, as SQLite compares, which path ranges rely on), and FTS5's
  `chunk_fts` becomes `chunk.tsv`, a generated, weighted `tsvector` with a GIN index.
- SQLite stays every AutoDoc's default. PostgreSQL is the server component's first. Searching the
  store on PostgreSQL and copying a SQLite store into it are later steps; opening it is below.
- A parity test applies the PostgreSQL scripts and requires SQLite's tables with the same columns
  each. Two differences are named: `chunk.tsv`, and the `writer_lease` table PostgreSQL alone has.

In the code: `sql/deployments/deployments.go`, `sql/deployments/postgres/`,
`sql/deployments/deployments_test.go`

## The store on PostgreSQL

`store.OpenAt` opens a store at a `Location`: a SQLite file, as `Open` does, or a PostgreSQL
database and schema. On PostgreSQL:

- **One writer connection, as on SQLite,** so the store's writes keep the order they have there,
  and a pool of readers, read-only by session. The schema is made when it is missing, and the
  PostgreSQL scripts applied in it.
- **A writer lease in place of the file's lock.** The store claims a row of `writer_lease` (scope
  `store`, script 000036) on a pool of its own, so a renew never waits for the writer's one
  connection. A lease another process holds is `ErrBusy`, naming the holder: one process serves a
  store, as on SQLite. Every write transaction confirms the lease as its first statement and holds
  it until the write ends, and the store renews it every third of its length. A renew that fails is tried again a thirtieth
  of it later, so a database that stalls through two of them does not cost the store its lease; every
  write would then be refused until AutoDoc is started again. The lease is the one
  the server's tenants hold ([server decisions](server.md#a-tenant-per-source-one-writer-each)).
- **The key is a file the location names,** since there is no store file to keep it beside.
- **What only a SQLite file has is refused,** `ErrNotSQLite`: the quick and whole checks, the
  damaged mark, vacuuming, compaction and the write-ahead log's checkpoint.
- **It is the server build's.** The PostgreSQL store, its driver and its lease build only with
  `-tags server`, as the rest of the server does, so the desktop builds carry no PostgreSQL code.
  Without the tag, `OpenAt` of a PostgreSQL location answers `ErrNoPostgresInThisBuild`, naming the
  server build.

Lifting the one writer connection would need each write path's order checked against PostgreSQL's
`READ COMMITTED`, where SQLite's single writer gives it for free.

In the code: `core/store/postgres.go` (server build), `core/store/location.go`,
`sql/deployments/postgres/000036_update_writer_lease.sql`

## Search on PostgreSQL

A store on PostgreSQL searches the same chunks with the engine's own full-text search:

- **The index is a column.** `chunk.tsv` is a generated tsvector under `autodoc_english`, title at
  class A, breadcrumb B, tags C and body D, with a GIN index. Nothing extra is joined, where SQLite
  joins its FTS5 table.
- **A query's words become a tsquery,** every word required (`&`) or, for the fallback, any one
  (`|`). The text is words only, as on SQLite: no operator a user types is read as syntax.
- **Matches rank by `ts_rank_cd`,** weighting title over breadcrumb and tags over body in the same
  proportions as SQLite's BM25 (1, 0.5, 0.5 and 0.1, since `ts_rank_cd` takes weights up to 1).
  Lexical scores are each engine's own, comparable within a store, never between engines.
- **The snippet is `ts_headline`** over the body, against the query bound a second time, the
  matched terms between the same marks. It is one fragment of at most 16 words and carries no
  ellipsis at a cut, where SQLite's starts or ends with "…". The hit's snippet is shown by the
  `search` result (`hits[].snippet`) and so by the Neovim picker's line: on a PostgreSQL store that
  line has no "…" at either end.

The match, the rank and the snippet bind the same query, through dao's `Match`, `RankQuery` and
`SnippetQuery`, so one declaration of the chunk serves both engines.

In the code: `core/index/tables.go` (`fullTextOn`), `core/index/engine.go`

## The daemon on PostgreSQL

`[store] engine = "postgres"` has the daemon open its store on PostgreSQL ([the store on
PostgreSQL](#the-store-on-postgresql)), the DSN read from the variable `dsn_env` names, never
written in the config. It is the server build's alone: a build without the server tag refuses it
when the config loads, after the fields' own checks, naming the server build. Four things a SQLite
store ties to its file have their own answer:

- **The store's identity** is a random id written once into a one-row `store_identity` table
  (script 000037) and read at every open; the daemon reports it as `store_id`. A hash of the DSN
  would name one store twice when it is spelt two ways, and would put a value made from a secret in
  a reported field. A database copied whole (a dump restored elsewhere) keeps its `store_id`, as it
  keeps every other row.
- **Finding the daemon:** a client never reads the database, so it never needs its credentials. It
  reaches the daemon on its configured socket, and the daemon's `sys.hello` says its `engine` and
  `schema`; a client whose config names another store refuses it, naming both. There is no
  lease-info file, having no folder to keep it beside; `store_id` is reported, for operators, and
  gates nothing. A client matches by engine and schema alone, so two databases that use one schema
  name are one store to it: a config whose DSN moved to another database while the old daemon still
  serves the socket reaches the old one. Give each database its own schema or socket, or stop the
  old daemon before the move. A client that starts the daemon reaches it while it waits out a
  killed predecessor's lease: the daemon binds its socket first, and the client's hello waits. The
  client is silent for that wait, up to the lease's length and a poll; the daemon's log names the
  holder at its first refusal.
- **A restart** waits out its predecessor's lease, at a poll, for at most the lease's length:
  released by a clean stop, the store opens within a poll; held by a daemon that was killed, once
  the lease expires. The first wait is logged with its holder.
- **The embedding's cache and setup** keep the daemon's own data directory, wherever the store is.
  `--check-store` and `--compact` refuse a store on PostgreSQL (`ErrNotSQLite`), and the daemon's
  start-up compaction leaves it to PostgreSQL's vacuum.
- **Search** is the store's own on either engine. Lexical search is PostgreSQL's full-text search
  ([search on PostgreSQL](#search-on-postgresql)). Semantic search is the same as on SQLite: the
  vectors are the store's `embedding` rows, read through the store and scanned by the daemon in its
  memory (1-bit codes, then an exact rerank), not pgvector; it is measured on SQLite only, and the
  setup reports no free space for a store with no folder.

In the code: `app/serve.go` (openPostgresStore), `internal/endpoint` (WithStore, StoreLocation,
CheckPostgresStore), `internal/client` (ForPaths), `core/store/postgres.go` (OpenAtWaiting, ID)

## Copying a SQLite store into PostgreSQL

`autodoc --copy-store-from <file.db>` copies a SQLite store into the config's store on PostgreSQL
(the server build), all or nothing.

- **Both stores are held** for the whole copy. The destination's writer lease is held, and so is
  the source's writer, so a daemon serving either one refuses the copy.
- **The destination is opened first** and must be empty, from its catalog alone. A copy refused
  for its destination leaves the file as it was.
- **Then the file is opened,** which applies this build's scripts to it, as any start of this build
  would. The command says which ones before it copies anything. The two stores must then name the
  same applied scripts.
- **The destination must be empty.** There is no merge.
- **What is copied:**
  - every table both stores have, with the columns read from PostgreSQL's catalog and checked
    against SQLite's;
  - parents before the tables that reference them.

  `chunk.tsv` is generated as each row lands. Left out:
  - FTS5's tables and `sqlite_sequence`;
  - each store's ledger of scripts;
  - the writer lease;
  - `store_identity`.
- **Values.** A value that does not fit its column is refused. The one coercion: an integral real
  number in an integer column copies as that integer; any other real number there is refused. Examples: text in an integer column,
  or text with a NUL byte or invalid UTF-8. Every such value is listed from one pass (table, column,
  row key; the first 50, then a count), and nothing is committed.
- **Ids and high-waters.** Rows keep their ids. Each identity sequence is set to the larger of its
  column's highest id and SQLite's `sqlite_sequence`. An AUTOINCREMENT table (event, todo_change,
  inbox_change) therefore never reuses a seq it gave out before deleting the rows above it.
- **The copy is a new store.** It keeps the `store_id` its own first open wrote. A copy that kept
  the file's id would make two stores answer to one name while the file still exists. A dump and
  restore of the database is not a copy, and keeps its id.
- **The key.** Sealed secrets are copied as their bytes, so the destination's `key_file` must hold
  the file's key.
  - If the destination has no key file, the file's key is written there, private to the user.
  - If it has the same key, the copy goes ahead.
  - If it has another key, the copy is refused before any row moves.

  The key's bytes are never printed or logged.
- **One transaction.**
  - The source is read from one snapshot. The destination is written in one fenced transaction,
    streamed through COPY. A batch is sent once it reaches 10,000 rows or 8 MB, so it holds at most
    one row more than 8 MB.
  - Before the commit, each table's row count must equal the file's and every sealed secret must
    open with the destination's key. The lease is then fenced again: the lease renews on its own
    connection throughout, and a copy that outlasted it is rolled back.
  - The transaction stays busy throughout, as its batches go. The writer's session ends a
    transaction left idle for twice the lease's length; that, too, rolls the copy back.
  - After the commit, the copied tables are analyzed, so the first searches plan with statistics.

In the code: `core/store/copy.go` (CopySQLite), `app/copystore.go`

## Workspace settings saved together

A workspace's settings are edited in one dialog with two tabs. Edit is what the workspace is and
which files it holds (name, root, patterns, file types, frontmatter schema). Advanced is how it is
indexed and embedded and, where the edition offers them, its databases.

Save sends only what changed, in one `workspace.configure`. The daemon checks every change as its
single-field verb would, saves them all in one store transaction, then does what each change needs
(serve under a new name, restart with new patterns, re-index for a new section size). A refused
change leaves every setting as it was, and the dialog opens again as it was typed. The single-field
verbs stay, for scripts and older clients.

In the code: `internal/daemon/configure.go`, `rpc/configure.go`, `tui/settings.go`,
`tui/qml/dialogs/WorkspaceSettings.qml`

## Databases attach to a workspace

A workspace is still a directory. It may also have a source database, where its `.view` files run,
and a destination, where its index and vectors live: the local store by default, or PostgreSQL with
pgvector. Each workspace has at most one connection of each role, in `workspace_connection`.

- A connection's DSN is sealed by the store's keyslot and bound to the workspace and the role. A
  client sees a summary (engine, host, database, user, schema, whether a password is set), never
  the DSN.
- A Postgres destination is keyed by the workspace's `uid`, which is stable across renames and
  unique across machines, never by the local id.
- The database features sit behind one switch, `edition.Databases`, reported by
  `sys.capabilities`. When it is off, the daemon refuses those settings and the TUI hides them.

In the code: `core/store/connections.go`, `core/edition/`, `rpc/workspaceport.go`, `rpc/server.go`

## A keyslot seals the store's secrets

Secrets the store keeps (an embedding provider's API key, a database DSN) are sealed with the
store's own key. The key is a file beside the store, `<store>.key`: 32 random bytes, mode 0600, made
the first time a secret is sealed. The store refuses to use it when anyone but its owner can read
it.

A secret is AES-256-GCM, a 12-byte nonce followed by the ciphertext. Its additional data names what
the secret is and whose it is, so a sealed value copied to another row opens nowhere. A copied store
without its key file opens no secret.

In the code: `core/store/keyslot.go`, `core/store/connections.go`

## One Postgres destination store

AutoDoc has exactly one PostgreSQL index implementation, `core/pgstore`, with its own scripts in
`core/pgstore/postgres/` and its own ledger, `autodoc_schema`. Its tenant is the workspace `uid`,
first in every key, carried by every join and filtered in every statement.

Its columns follow what AutoDoc's indexer reads:

- **Kept:** each chunk's embed text, the document's indexer identity (stored verbatim) and source
  version, and each chunk's title and tags, so lexical ranking weighs title, breadcrumb, tags and
  body as SQLite's 10 : 5 : 5 : 1 does.
- **Dropped:** what serves only SQLite's mechanics: chunk generations (PostgreSQL's snapshots do
  that job), chunk ids, the commit watermark of the in-memory code index.
- **Deferred:** aliases, frontmatter diagnostics, name lookups and relations. The writer port lists
  them as `pgwriter.Deferred`, and a workspace that needs one may not be served by a Postgres
  destination until it is kept.

Lexical search uses `rag_english`, Snowball English stemming with no stop words, so every query word
stays required, as it does in SQLite. Semantic search scans exactly; an approximate index is a
measured follow-up.

In the code: `core/pgstore/`, `core/pgstore/pgwriter/pgwriter.go`, `core/pgstore/postgres/`

## A workspace keeps two models' vectors

A workspace keeps vectors for its active model and its target, and for no other model. The target is
the model its indexer is filling: the active one outside a switch, a new one during a switch. Both
are recorded on the `model` row, so a store-level sweep can read them for any workspace.

Every other model is reclaimed: its vectors are deleted in batches of 2,000, each its own write
transaction so other writes go on between them, then its row. Each batch first checks that the model
is still neither active nor the target, so a model switched back to keeps what is left. A reclaim
cut short leaves an inactive model with fewer vectors, which the next sweep finishes. Switching back
to a reclaimed model embeds it again from scratch.

In the code: `core/index/reclaim.go`, `core/index/semantic.go`

## When a model is reclaimed

- **A switch completes.** Once the flip to the new model is committed and published, the old model
  is no longer the target and is reclaimed. A query that began before the flip still reads the old
  vectors from its snapshot.
- **The target moves.** `setupModels` clears the target on a model it no longer fills, and that
  model is reclaimed unless it is the active one. This covers `embedding.cancel_switch` and a switch
  to a third model mid-switch: a cancelled switch loses its progress.
- A late batch of vectors for a model no longer active or targeted is dropped, never stored.

In the code: `core/index/semantic.go`, `core/index/reclaim.go`, `internal/daemon/embedding.go`

## The start sweep

When the daemon starts, after the workspaces are open, a sweep runs in the background across every
stored workspace, served or not, with or without a provider. It reclaims every model that is neither
active nor the recorded target. A workspace with an indexer is swept through it, after its
`setupModels` has recorded the target; one with no indexer is swept through the store. The sweep
runs while the daemon serves, and reports what it removed as a `models.reclaimed` notice.

In the code: `internal/daemon/reclaim.go`, `app/serve.go`, `tui/events.go`

## Removing a provider retires its model

Removing the provider in use (AI models, Remove, or `embedding.remove`) deletes its record and, in
the same store transaction, clears active and target on the model it served in every workspace,
unless another stored provider has the same kind and model name. Semantic search then goes off, and
the retired model's vectors are reclaimed in the background, through the store. A failed removal
changes nothing.

A removal with no provider in use takes the same path, so a model kept active for another provider
is retired with the last one. While another provider is in use, its model is left: it may still be
answering until a switch's flip. The confirmation says what the removal deletes.

In the code: `internal/daemon/embedding.go`, `core/store/providers.go`, `tui/searchsetup/providers.go`

## Purging refuses the active model and the target

`index.purge_model` reclaims an unused model at once, instead of at the next start. On the active
model it is refused with what to do instead (choose another model, or remove its provider); on a
switch's target it is refused with "cancel the switch", which reclaims it.

In the code: `core/index/semantic.go`

## The store compacts

SQLite puts the pages a delete frees on its freelist: the file does not shrink, and the rows kept
stay among the gaps. So, once every workspace's start sweep has succeeded, a store not yet in
incremental auto-vacuum mode is converted with one `VACUUM`, which also rewrites every table
contiguously. After that, each reclaim ends with `PRAGMA incremental_vacuum`, which returns its pages
to the file system.

- The conversion runs on the writer's connection, outside any transaction: writes wait, and reads
  go on from their WAL snapshots.
- It first requires free space of twice the store's file beside the store, and puts SQLite's
  temporary files there (`SQLITE_TMPDIR`), never in the system's temp directory. Without the room it
  is skipped, noticed, and retried at the next start.
- A start whose sweep failed for any workspace leaves the compaction to a later start, so no
  leftovers are kept out of the one rewrite.
- `autodoc --compact`, with the daemon stopped, reclaims every unused model and runs `VACUUM`
  again, for a store that switches models often.

In the code: `core/store/compact.go`, `internal/daemon/reclaim.go`, `app/compact.go`

## pgstore reclaims models too

In a Postgres store the same rule holds per tenant: embeddings of any model but the active one and
the target are deleted by `ReclaimModels`, in batches, each its own transaction that reads the two
models again. Its writer calls it after a flip, after a change of target, and at its start.
PostgreSQL's own autovacuum reclaims the space; AutoDoc compacts nothing there.

In the code: `core/pgstore/store.go`, `enterprise/embedder/embedder.go`

## pgstore sweeps its orphans

A tenant's vector of a text no chunk of the tenant has is an orphan: a document rewritten keeps its
old texts' vectors, and a vector the embedding worker stores for a text a delete has just taken is
left too. `SweepEmbeddings` deletes them, under every model, in batches of 5,000, each its own
transaction that reads the orphans and deletes them with the same `NOT EXISTS` evaluated again, so
a text that gains a chunk between the two keeps its vector.

The ingester runs it under the tenant's lease, between its own writes: after every complete
refresh, and after a pass that wrote at most once every 15 minutes. A sweep that finds nothing is
an anti-join of the tenant's vectors against its chunks; the interval keeps a minute's passes from
paying it each time. A search running meanwhile reads no row a sweep deletes: it joins every vector
to a chunk. The status counts the vectors swept as `vectors_swept`.

In the code: `core/pgstore/store.go`, `enterprise/ingest/ingest.go`

## Protocol 16 gates the deleting verbs

From protocol 16, `embedding.cancel_switch` deletes the partial target's vectors and
`embedding.remove` the removed provider's model's. An older client expects them to keep the vectors,
which the start sweep would delete anyway, so a session below 16 is refused those two verbs, saying
so. Every other verb serves it as before.

In the code: `rpc/args.go`, `rpc/server.go`

## Vectors follow their chunks

A workspace keeps a vector only while some chunk of it, alive or dead, has its text. A dead chunk
keeps its text's vector until gc deletes the chunk, and a text two documents share keeps it while
either has it. A text that comes back after its vector went is embedded again.

The writer keeps this in the transaction that would break it: gc and a document's removal delete the
vectors of the texts whose last chunk they deleted, and a batch of vectors stores none for a text no
chunk has (it was replaced while the provider embedded it). Each check is a lookup in the
`chunk_text` index on `chunk(workspace_id, text_hash)`.

In the code: `core/index/vectors.go`, `core/index/indexer.go`, `core/index/semantic.go`

## The orphan pass at start

What a store held before, or what a missed path left, is swept once a start, per workspace, after
its model sweep. A batch reads the next 2,000 vector keys after a cursor, in key order, looks their
texts up in `chunk_text`, and deletes those no chunk has. A batch's work is bounded by the keys it
examines, and a document committed meanwhile waits at most one batch. A workspace with an indexer is
swept through its writer; one without, through the store.

The store is compacted only once every workspace's model sweep and orphan pass have succeeded. The
pass logs `embedding.orphans.swept` with its count: after the first start, a count other than zero
means a path missed the rule.

In the code: `internal/daemon/reclaim.go`, `core/index/vectors.go`, `core/index/tables.go`

## Status is computed once per commit

`index.status` is computed in one read transaction, which reads the workspace's `commit_seq`, the
store's counts, the model's coverage and whether any document is not ready, and is kept under that
seq and model. Every writer transaction bumps `commit_seq`, so a later call at the same seq is
answered from one row. Clients that poll an idle workspace every second or two cost nothing more.

One computation runs at a time; a call that waited reads `commit_seq` again and computes if it has
moved, so no caller is answered for a superseded commit. The change log's head and oldest retained
seq, and what lives in memory, are read on every call.

In the code: `core/index/status.go`

## Readiness follows the batch

When a batch of vectors completes some documents, only those documents' texts are looked up, by key,
so the cost follows the batch and not the vectors the workspace holds. Past one lookup list (a very
large document), or for every document at once (a flip), the model's vectors are read once through
their index instead. The documents a batch touches are found through `chunk_text` with a plain
select, which SQLite plans through that index.

In the code: `core/index/semantic.go`
