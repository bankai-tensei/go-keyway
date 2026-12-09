CREATE TABLE IF NOT EXISTS note_index (
    note_id uuid PRIMARY KEY,
    word_count bigint NOT NULL,
    indexed_at timestamptz NOT NULL
);
