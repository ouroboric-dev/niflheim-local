---
title: niflheim-local architecture
status: draft
date: 2026-12-13
related: [https://github.com/ouroboric-dev/yggdrasil/blob/main/docs/2-engineering/specs/2026-10-11-yggdrasil-v0-spec.md]
style: reference
---

# niflheim-local architecture

The Niflheim realm's local flavor: the services a product runs on and its start script, for one machine with no cloud.

## Responsibilities

- Is a runtime realm (spec §9.4, as changed by the gallery runtime): it provides the services a product runs on and
  its start script, and no leaf, stack, leaf template or check ladder.
- Holds `pack.yaml`, which names the services (Postgres 18 as `postgres` on port 5432, SeaweedFS 4.45 as `s3` on
  port 8333, both by image digest) and says which need each one provides (`provides`). `helheim-go` still holds
  its own copy of the services and drops it when it declares `needs`. `pack_test.go` checks the pack against
  `gungnir.Needs`.
- Gives each service an optional `local:` block in `pack.yaml` (change product-starter-files): what a local run
  (`make up`) needs and a sandbox does not. That is its named volumes, healthcheck, entrypoint and command, and the
  secrets `make up` generates, with the environment that reads them. Postgres mounts `postgres-data` at
  `/var/lib/postgresql` and is ready when `pg_isready` answers. SeaweedFS writes its identity file from
  `S3_ACCESS_KEY_ID` and `S3_SECRET_ACCESS_KEY` at each start, and is ready when S3 answers and the master can place
  volumes. A sandbox ignores the block. `compose_version` names the Docker Compose the root files need.
- Holds the product's root files as Go `text/template` files in `templates/starter/`, one `X.tmpl` per file:
  `compose.yaml`, `Makefile`, `.env.example`, `.gitignore` and `.devcontainer/devcontainer.json`. Odin renders
  them with Gungnir's `starter.Render` and a model of the product (`ygg project init`). `compose.yaml` runs the
  services that some leaf needs, with their `local:` blocks, at the pack's images, and builds each leaf from its `Containerfile`. Only a
  leaf with a host port is published. The `Makefile` has `help` (the default goal), `up`, `down`, `logs`, `ps`,
  `lint`, `test`, `check` and `reset-volumes`. `make up` checks the compose version, writes `.env` with random keys
  (and appends a key an older `.env` lacks, never touching its other lines), fetches the leaves in a fresh clone, and starts compose. `lint` and `test` run each leaf's
  `make` commands in its dev container image. The file ends with `-include host.mk` for the product's own host
  targets. `starter_test.go` renders them with a fixture model and runs the `Makefile` against a fake compose.
- Names the product start script in `pack.yaml` (`product.start`).
- Holds the product start script, `templates/product/start.sh`, which Odin's `init` writes at a project's root as
  `start.sh`. In the grader (one container, no network, an ordinary user) it starts Postgres, SeaweedFS, the API and
  the web leaf, gives each leaf the runtime names of spec §9.4, and serves everything on port 3000. The product keeps
  its data under `/app/.data/` (spec §9.3, §9.4). `productstart_test.go` runs it against stand-in tools. A product
  that is only a web app (`umbrella.yaml` lists no `repos/api` and there is none; Yggdrasil change
  `2026-12-23-web-only-product`) has the web leaf alone: no database, no store, no `.data/`.
- Has no graph. A build realm declares what its leaves need (`needs`); this realm answers with the services.
- Its templates are copied into products, so they are MIT-licensed (`templates/`).

## Depends on

- Gungnir, for the pack schema and the starter renderer (`starter`).
- Odin, which reads the pack, starts the services, writes the start script and renders the root files.

## Source

The v0 engineering spec. When this page and the spec differ, the spec wins.
