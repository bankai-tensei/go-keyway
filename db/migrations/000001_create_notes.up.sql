CREATE TABLE IF NOT EXISTS notes (
    id uuid PRIMARY KEY,
    title varchar(255) NOT NULL,
    body text NOT NULL,
    published_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);
