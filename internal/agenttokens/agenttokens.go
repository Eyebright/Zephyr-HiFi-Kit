// Package agenttokens stores the revocable bearer credentials that let external
// agents reach the server's Streamable HTTP MCP endpoint. Only the SHA-256 of a
// secret is kept; the plaintext is returned once at creation and can never be
// recovered. Two tiers: "read" answers query tools only, "control" adds
// playback and device changes.
package agenttokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/store"
)

const (
	ScopeRead    = "read"
	ScopeControl = "control"
)

var ErrNotFound = errors.New("agent token not found")

type Token struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Scope     string `json:"scope"`
	CreatedAt int64  `json:"created_at"`
	LastUsed  int64  `json:"last_used"`
}

type Service struct{ db *sql.DB }

func New(s *store.Store) *Service { return &Service{db: s.DB} }

// Create returns the stored row plus the one-time plaintext secret.
func (s *Service) Create(ctx context.Context, label, scope string) (Token, string, error) {
	if scope != ScopeRead && scope != ScopeControl {
		return Token{}, "", errors.New("智能体令牌范围只支持 read 或 control")
	}
	label = strings.TrimSpace(label)
	if len([]rune(label)) > 40 {
		return Token{}, "", errors.New("令牌名称过长")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Token{}, "", err
	}
	secret := "zhi_" + base64.RawURLEncoding.EncodeToString(raw)
	t := Token{ID: "at-" + uuid.NewString(), Label: label, Scope: scope, CreatedAt: time.Now().Unix()}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO agent_tokens(id,hash,label,scope,created_at) VALUES(?,?,?,?,?)`,
		t.ID, hashSecret(secret), t.Label, t.Scope, t.CreatedAt); err != nil {
		return Token{}, "", err
	}
	return t, secret, nil
}

func (s *Service) List(ctx context.Context) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,label,scope,created_at,last_used FROM agent_tokens ORDER BY created_at DESC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Label, &t.Scope, &t.CreatedAt, &t.LastUsed); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Delete removes one token by id. An unknown id is reported, never ignored.
func (s *Service) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM agent_tokens WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Authenticate maps a bearer secret to its row and scope. It reports
// ErrNotFound for unknown, revoked or malformed secrets without distinguishing
// them, and refreshes last_used at most once a minute so a chatty agent does
// not turn every tool call into a write.
func (s *Service) Authenticate(ctx context.Context, secret string) (Token, error) {
	secret = strings.TrimSpace(secret)
	if len(secret) < 20 || len(secret) > 128 {
		return Token{}, ErrNotFound
	}
	var t Token
	err := s.db.QueryRowContext(ctx, `SELECT id,label,scope,created_at,last_used FROM agent_tokens WHERE hash=?`, hashSecret(secret)).
		Scan(&t.ID, &t.Label, &t.Scope, &t.CreatedAt, &t.LastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, err
	}
	if time.Now().Unix()-t.LastUsed > 60 {
		_, _ = s.db.ExecContext(ctx, `UPDATE agent_tokens SET last_used=? WHERE id=?`, time.Now().Unix(), t.ID)
	}
	return t, nil
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
