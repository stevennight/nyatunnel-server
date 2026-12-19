-- Upstream protocol, dual port (for auto scheme), subpath and TLS verification options
-- for Web (type = 'https') tunnels.
ALTER TABLE tunnels ADD COLUMN local_scheme          TEXT    NOT NULL DEFAULT 'http';
ALTER TABLE tunnels ADD COLUMN local_https_port      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tunnels ADD COLUMN local_path            TEXT    NOT NULL DEFAULT '';
ALTER TABLE tunnels ADD COLUMN local_tls_skip_verify INTEGER NOT NULL DEFAULT 0;
