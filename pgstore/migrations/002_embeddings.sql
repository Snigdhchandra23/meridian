-- Needs the pgvector extension. On Amazon RDS this works for a user with the
-- rds_superuser role, or run CREATE EXTENSION vector once as an admin.
CREATE EXTENSION IF NOT EXISTS vector;

-- One vector length per installation (the column type is fixed). The model
-- name separates vectors from different models of the same length.
CREATE TABLE {s}.node_embeddings (
    version_id bigint      NOT NULL,
    node_id    text        NOT NULL,
    model      text        NOT NULL,
    embedding  vector({dims}) NOT NULL,
    PRIMARY KEY (version_id, node_id, model),
    FOREIGN KEY (version_id, node_id) REFERENCES {s}.nodes (version_id, node_id) ON DELETE CASCADE
);
CREATE INDEX node_embeddings_hnsw ON {s}.node_embeddings USING hnsw (embedding vector_cosine_ops);
