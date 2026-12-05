CREATE TABLE project_credentials (
    project_dir TEXT PRIMARY KEY NOT NULL CHECK (length(trim(project_dir)) > 0),
    credential_id INTEGER NOT NULL REFERENCES credentials(id) ON DELETE CASCADE,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
