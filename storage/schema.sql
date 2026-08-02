CREATE TABLE IF NOT EXISTS urls (
    id SERIAL PRIMARY KEY,
    code TEXT UNIQUE NOT NULL,
    original_url TEXT NOT NULL,
    created_at TIMESTAMPTZ DEFAULT now(),
    expires_at TIMESTAMPTZ,
    click_count INTEGER DEFAULT 0
);