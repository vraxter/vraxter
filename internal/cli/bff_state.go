package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
	_ "modernc.org/sqlite"

	"github.com/vraxter/ui/web"
)

type webBFFConfigFile struct {
	Listen             string `yaml:"listen"`
	SessionTTL         string `yaml:"session_ttl"`
	SecureCookies      bool   `yaml:"secure_cookies"`
	TrustedAuditPubKey string `yaml:"trusted_audit_pubkey"`
	OIDC               struct {
		Issuer                string `yaml:"issuer"`
		ClientID              string `yaml:"client_id"`
		RedirectURI           string `yaml:"redirect_uri"`
		AuthorizationEndpoint string `yaml:"authorization_endpoint"`
		TokenEndpoint         string `yaml:"token_endpoint"`
		Claim                 string `yaml:"claim"`
		RequireEmailVerified  bool   `yaml:"require_email_verified"`
		JWKSFile              string `yaml:"jwks_file"`
		JWKSURL               string `yaml:"jwks_url"`
		DisableBootstrapLogin bool   `yaml:"disable_bootstrap_login"`
		StateDB               string `yaml:"state_db"`
	} `yaml:"oidc"`
}

func loadWebBFFConfigFile(path string) (webBFFConfigFile, error) {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return webBFFConfigFile{}, fmt.Errorf("read --web-config: %w", err)
	}
	var cfg webBFFConfigFile
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return webBFFConfigFile{}, fmt.Errorf("parse --web-config YAML: %w", err)
	}
	return cfg, nil
}

// sqliteOIDCStateStore persists OIDC PKCE states and anti-replay token hashes
// in SQLite WAL so replay protection and active login challenges survive BFF restarts.
type sqliteOIDCStateStore struct {
	mu sync.Mutex
	db *sql.DB
}

func openSQLiteOIDCStateStore(dbPath string) (*sqliteOIDCStateStore, error) {
	absPath, err := filepath.Abs(strings.TrimSpace(dbPath))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(absPath) + "?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	const ddl = `
CREATE TABLE IF NOT EXISTS oidc_auth_states (
	state         TEXT PRIMARY KEY,
	nonce         TEXT NOT NULL,
	code_verifier TEXT NOT NULL,
	redirect_uri  TEXT NOT NULL,
	expires_ns    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS oidc_used_tokens (
	token_key  TEXT PRIMARY KEY,
	expires_ns INTEGER NOT NULL
);`
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &sqliteOIDCStateStore{db: db}, nil
}

func (s *sqliteOIDCStateStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *sqliteOIDCStateStore) SaveAuthState(ctx context.Context, st web.OIDCAuthState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowNS := time.Now().UTC().UnixNano()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM oidc_auth_states WHERE expires_ns <= ?`, nowNS)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO oidc_auth_states (state, nonce, code_verifier, redirect_uri, expires_ns)
VALUES (?, ?, ?, ?, ?)`,
		st.State, st.Nonce, st.CodeVerifier, st.RedirectURI, st.ExpiresAt.UTC().UnixNano(),
	)
	return err
}

func (s *sqliteOIDCStateStore) ConsumeAuthStateOnce(ctx context.Context, state string, now time.Time) (web.OIDCAuthState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return web.OIDCAuthState{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var st web.OIDCAuthState
	var expNS int64
	err = tx.QueryRowContext(ctx, `
SELECT state, nonce, code_verifier, redirect_uri, expires_ns
FROM oidc_auth_states WHERE state = ?`, state).Scan(&st.State, &st.Nonce, &st.CodeVerifier, &st.RedirectURI, &expNS)
	if errors.Is(err, sql.ErrNoRows) {
		return web.OIDCAuthState{}, false, nil
	}
	if err != nil {
		return web.OIDCAuthState{}, false, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM oidc_auth_states WHERE state = ?`, state)
	if err != nil {
		return web.OIDCAuthState{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return web.OIDCAuthState{}, false, err
	}
	affected, _ := res.RowsAffected()
	if affected != 1 {
		return web.OIDCAuthState{}, false, nil
	}
	st.ExpiresAt = time.Unix(0, expNS).UTC()
	if now.UTC().After(st.ExpiresAt) {
		return web.OIDCAuthState{}, false, nil
	}
	return st, true, nil
}

func (s *sqliteOIDCStateStore) MarkTokenUsedOnce(ctx context.Context, tokenKey string, expiresAt, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowNS := now.UTC().UnixNano()
	expNS := expiresAt.UTC().UnixNano()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	_, _ = tx.ExecContext(ctx, `DELETE FROM oidc_used_tokens WHERE token_key = ? AND expires_ns <= ?`, tokenKey, nowNS)
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO oidc_used_tokens (token_key, expires_ns) VALUES (?, ?)`, tokenKey, expNS)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected == 0, nil
}
