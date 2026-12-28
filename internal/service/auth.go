package service

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/security"
)

// AuthRepository is the persistence capability required by AuthService.
type AuthRepository interface {
	CreateUserWithDefaults(ctx context.Context, username, passwordHash string) (domain.User, error)
	FindUserForLogin(ctx context.Context, username string) (domain.User, string, error)
	CreateSession(ctx context.Context, userID, tokenHash string, expiresAt, now time.Time) error
	FindSessionUser(ctx context.Context, tokenHash string, now time.Time) (domain.User, error)
	RevokeSession(ctx context.Context, tokenHash string, now time.Time) error
	LedgerMetadata(ctx context.Context, userID string) (domain.LedgerMetadata, error)
}

// AuthService handles account bootstrap, password verification and sessions.
type AuthService struct {
	repository AuthRepository
	sessionTTL time.Duration
	now        func() time.Time
}

// NewAuthService constructs authentication use cases.
func NewAuthService(repository AuthRepository, sessionTTL time.Duration) *AuthService {
	return &AuthService{repository: repository, sessionTTL: sessionTTL, now: time.Now}
}

// CreateUser provisions a user and default ledger metadata.
func (s *AuthService) CreateUser(ctx context.Context, username, password string) (domain.User, error) {
	username = strings.TrimSpace(username)
	length := utf8.RuneCountInString(username)
	if length < 3 || length > 32 {
		return domain.User{}, fmt.Errorf("%w: username must contain 3 to 32 characters", domain.ErrInvalidInput)
	}
	passwordLength := utf8.RuneCountInString(password)
	if passwordLength < 8 || passwordLength > 128 {
		return domain.User{}, fmt.Errorf("%w: password must contain 8 to 128 characters", domain.ErrInvalidInput)
	}
	hash, err := security.HashPassword(password)
	if err != nil {
		return domain.User{}, err
	}
	return s.repository.CreateUserWithDefaults(ctx, username, hash)
}

// Login verifies credentials and creates a random server-side session.
func (s *AuthService) Login(ctx context.Context, username, password string) (domain.User, string, time.Time, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return domain.User{}, "", time.Time{}, domain.ErrInvalidCredentials
	}
	user, hash, err := s.repository.FindUserForLogin(ctx, username)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	valid, err := security.VerifyPassword(hash, password)
	if err != nil || !valid {
		return domain.User{}, "", time.Time{}, domain.ErrInvalidCredentials
	}
	token, tokenHash, err := security.NewSessionToken()
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	now := s.now().UTC()
	expiresAt := now.Add(s.sessionTTL)
	if err := s.repository.CreateSession(ctx, user.ID, tokenHash, expiresAt, now); err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	return user, token, expiresAt, nil
}

// Authenticate resolves a raw cookie token into the current user.
func (s *AuthService) Authenticate(ctx context.Context, token string) (domain.User, error) {
	if token == "" {
		return domain.User{}, domain.ErrUnauthenticated
	}
	return s.repository.FindSessionUser(ctx, security.HashSessionToken(token), s.now().UTC())
}

// Logout revokes token if present.
func (s *AuthService) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.repository.RevokeSession(ctx, security.HashSessionToken(token), s.now().UTC())
}

// Metadata returns manual entry options for the authenticated user.
func (s *AuthService) Metadata(ctx context.Context, userID string) (domain.LedgerMetadata, error) {
	return s.repository.LedgerMetadata(ctx, userID)
}
