CREATE TABLE {s}.graphs (
    id         bigserial   PRIMARY KEY,
    name       text        NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- One row per immutable graph version. document is the canonical JSON exactly
-- as hashed (json, not jsonb, so the text and its digest never drift).
CREATE TABLE {s}.graph_versions (
    id         bigserial   PRIMARY KEY,
    graph_id   bigint      NOT NULL REFERENCES {s}.graphs (id),
    version    text        NOT NULL,
    digest     text        NOT NULL,
    document   json        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (graph_id, version)
);
CREATE INDEX graph_versions_digest ON {s}.graph_versions (graph_id, digest);

-- Projection of document for queries. Evaluation never reads these tables.
CREATE TABLE {s}.nodes (
    version_id bigint  NOT NULL REFERENCES {s}.graph_versions (id) ON DELETE CASCADE,
    node_id    text    NOT NULL,
    kind       text    NOT NULL DEFAULT '',
    tags       text[]  NOT NULL DEFAULT '{}',
    entry      boolean NOT NULL DEFAULT false,
    body       jsonb   NOT NULL,
    PRIMARY KEY (version_id, node_id)
);

CREATE TABLE {s}.edges (
    version_id bigint NOT NULL REFERENCES {s}.graph_versions (id) ON DELETE CASCADE,
    from_id    text   NOT NULL,
    to_id      text   NOT NULL,
    type       text   NOT NULL,
    body       jsonb  NOT NULL,
    PRIMARY KEY (version_id, from_id, to_id, type)
);
CREATE INDEX edges_to ON {s}.edges (version_id, to_id);

CREATE TABLE {s}.weight_sets (
    id         bigserial   PRIMARY KEY,
    graph      text        NOT NULL,
    name       text        NOT NULL,
    version    text        NOT NULL,
    digest     text        NOT NULL,
    document   jsonb       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (graph, name, version)
);

-- Decision records hold ids, a one-way inputs hash and the trace, never facts.
CREATE TABLE {s}.decisions (
    id               bigserial   PRIMARY KEY,
    graph            text        NOT NULL,
    version          text        NOT NULL,
    digest           text        NOT NULL,
    weight_set_digest text       NOT NULL DEFAULT '',
    inputs_hash      text        NOT NULL,
    next             text[]      NOT NULL DEFAULT '{}',
    trace            jsonb,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX decisions_lookup ON {s}.decisions (graph, inputs_hash, created_at DESC, id DESC);
