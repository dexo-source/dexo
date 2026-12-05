CREATE TABLE credentials (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CONSTRAINT chk_credentials_name CHECK (length(trim(name)) > 0),
    platform TEXT NOT NULL CONSTRAINT chk_credentials_platform CHECK (platform IN ('github', 'gitlab')),
    username TEXT NOT NULL,
    token TEXT NOT NULL CONSTRAINT chk_credentials_token CHECK (length(trim(token)) > 0),
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE UNIQUE INDEX idx_credentials_name ON credentials (name);
