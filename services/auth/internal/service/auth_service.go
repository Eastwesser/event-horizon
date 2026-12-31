// Package service — auth business logic (Week 6: access + refresh JWT).
package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	jwtauth "github.com/Eastwesser/event-horizon/services/auth/internal/jwt"
	"github.com/Eastwesser/event-horizon/services/auth/internal/model"
	"github.com/Eastwesser/event-horizon/services/auth/internal/repository"
)

const bcryptCost = 12

// Public registration may only create role=user. Author is granted via Wave 3 approval.
var validPublicRoles = map[string]bool{"user": true}
var validRoles = map[string]bool{"user": true, "author": true, "admin": true}

// TokenPair is returned by Login / RefreshToken.
type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64
	UserID       string
	Role         string
}

type authService struct {
	repo   repository.UserRepository
	cache  *repository.RedisAuthRepo
	tokens *jwtauth.Manager
}

type AuthService interface {
	Register(ctx context.Context, email, password, role string) (userID, resolvedRole string, err error)
	Login(ctx context.Context, email, password string) (*TokenPair, error)
	ValidateToken(ctx context.Context, tokenString string) (userID, email, role string, err error)
	RefreshToken(ctx context.Context, refreshToken string) (*TokenPair, error)
	Whoami(ctx context.Context, accessToken string) (*model.User, error)
	Logout(ctx context.Context, tokenString string) error
	ChangePassword(ctx context.Context, userID, oldPassword, newPassword string) error
	GetUser(ctx context.Context, userID string) (*model.User, error)
	UpdateNickname(ctx context.Context, userID, nickname string) error
	UpdateRole(ctx context.Context, userID, role string) error
	GetUserScores(ctx context.Context, userID string) (map[string]int32, int32, error)
	ListUsers(ctx context.Context, query string, limit, offset int) ([]*model.User, int64, error)
}

func NewAuthService(repo repository.UserRepository, cache *repository.RedisAuthRepo, tokens *jwtauth.Manager) AuthService {
	return &authService{repo: repo, cache: cache, tokens: tokens}
}

// NewAuthServiceLegacy keeps older call sites working (tests / gradual migrate).
func NewAuthServiceLegacy(repo repository.UserRepository, cache *repository.RedisAuthRepo, jwtSecret string, expHours int) AuthService {
	access := 15 * time.Minute
	refresh := 7 * 24 * time.Hour
	if expHours > 0 && expHours < 24 {
		// treat small values as access hours for backward-compat tests
		access = time.Duration(expHours) * time.Hour
	}
	return NewAuthService(repo, cache, jwtauth.NewManager(jwtSecret, access, refresh))
}

func (s *authService) Register(ctx context.Context, email, password, role string) (string, string, error) {
	existing, err := s.repo.GetByEmail(ctx, email)
	if err != nil {
		return "", "", err
	}
	if existing != nil {
		return "", "", model.ErrUserAlreadyExists
	}
	role = strings.TrimSpace(role)
	if role == "" {
		role = "user"
	}
	if !validPublicRoles[role] {
		return "", "", fmt.Errorf("%w: public registration only allows role=user", model.ErrInvalidRole)
	}
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", "", err
	}
	userID, err := s.repo.Create(ctx, email, string(hashedPassword), role)
	if err != nil {
		return "", "", err
	}
	return userID, role, nil
}

func (s *authService) Login(ctx context.Context, email, password string) (*TokenPair, error) {
	user, err := s.repo.GetByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, model.ErrInvalidCredentials
	}

	// Нормализация $2y$ → $2b$
	// Go-bcrypt понимает только $2a$ и $2b$, а $2y$ — тот же алгоритм, но с другим префиксом.
	hash := user.PasswordHash
	if strings.HasPrefix(hash, "$2y$") {
		hash = "$2b$" + hash[4:]
	}

	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return nil, model.ErrInvalidCredentials
	}

	role := user.Role
	if role == "" {
		role = "user"
	}
	return s.issuePair(ctx, user.ID, user.Email, role)
}

func (s *authService) issuePair(ctx context.Context, userID, email, role string) (*TokenPair, error) {
	access, accessJTI, accessExp, err := s.tokens.GenerateAccessToken(userID, email, role)
	if err != nil {
		return nil, err
	}
	refresh, refreshJTI, refreshExp, err := s.tokens.GenerateRefreshToken(userID, email, role)
	if err != nil {
		return nil, err
	}
	if s.cache != nil {
		if err := s.cache.CreateSession(ctx, accessJTI, userID, time.Until(accessExp)); err != nil {
			log.Printf("auth: store access session failed: %v", err)
		}
		if err := s.cache.SaveRefresh(ctx, refreshJTI, userID, time.Until(refreshExp)); err != nil {
			log.Printf("auth: store refresh failed: %v", err)
		}
	}
	return &TokenPair{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresIn:    int64(s.tokens.AccessTTL().Seconds()),
		UserID:       userID,
		Role:         role,
	}, nil
}

func (s *authService) ValidateToken(ctx context.Context, tokenString string) (string, string, string, error) {
	claims, err := s.tokens.ValidateAccessToken(tokenString)
	if err != nil {
		// legacy tokens without type=access may still validate as MapClaims via fallback
		return "", "", "", model.ErrInvalidToken
	}
	if s.cache != nil && claims.JTI != "" {
		exists, cacheErr := s.cache.SessionExists(ctx, claims.JTI)
		if cacheErr != nil {
			log.Printf("auth: Redis session check failed: %v", cacheErr)
			return "", "", "", model.ErrSessionStoreUnavailable
		}
		if !exists {
			return "", "", "", model.ErrSessionRevoked
		}
	}
	return claims.UserID, claims.Email, claims.Role, nil
}

func (s *authService) RefreshToken(ctx context.Context, refreshToken string) (*TokenPair, error) {
	claims, err := s.tokens.ValidateRefreshToken(refreshToken)
	if err != nil {
		return nil, model.ErrInvalidToken
	}
	if s.cache != nil && claims.JTI != "" {
		ok, cacheErr := s.cache.RefreshExists(ctx, claims.JTI)
		if cacheErr != nil {
			log.Printf("auth: Redis refresh check failed: %v", cacheErr)
			return nil, model.ErrSessionStoreUnavailable
		}
		if !ok {
			// Reuse of a rotated refresh jti: revoke the whole user session set (P1-19).
			_ = s.cache.DeleteAllSessionsForUser(ctx, claims.UserID)
			_ = s.cache.DeleteAllRefreshForUser(ctx, claims.UserID)
			return nil, model.ErrSessionRevoked
		}
		_ = s.cache.DeleteRefresh(ctx, claims.JTI, claims.UserID)
	}
	// Re-read role from DB so approve/UpdateRole is picked up without re-login.
	role := claims.Role
	email := claims.Email
	if user, err := s.GetUser(ctx, claims.UserID); err == nil && user != nil {
		if user.Role != "" {
			role = user.Role
		}
		if user.Email != "" {
			email = user.Email
		}
	}
	return s.issuePair(ctx, claims.UserID, email, role)
}

func (s *authService) Whoami(ctx context.Context, accessToken string) (*model.User, error) {
	userID, _, _, err := s.ValidateToken(ctx, accessToken)
	if err != nil {
		return nil, err
	}
	return s.GetUser(ctx, userID)
}

func (s *authService) Logout(ctx context.Context, tokenString string) error {
	if s.cache == nil {
		return nil
	}
	claims, err := jwtauth.ParseUnverified(tokenString)
	if err != nil {
		return err
	}
	if claims.JTI == "" {
		return nil
	}
	switch claims.Type {
	case jwtauth.TokenTypeRefresh:
		return s.cache.DeleteRefresh(ctx, claims.JTI, claims.UserID)
	default:
		// access or legacy — drop jti from user session set when known
		if claims.UserID != "" {
			return s.cache.DeleteSessionForUser(ctx, claims.JTI, claims.UserID)
		}
		return s.cache.DeleteSession(ctx, claims.JTI)
	}
}

func (s *authService) GetUser(ctx context.Context, userID string) (*model.User, error) {
	if s.cache != nil {
		cached, err := s.cache.GetUserCache(ctx, userID)
		if err == nil {
			return cached, nil
		}
		if !errors.Is(err, repository.ErrCacheMiss) {
			log.Printf("auth: Redis GetUserCache failed: %v", err)
		}
	}
	user, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user != nil && s.cache != nil {
		if cacheErr := s.cache.SetUserCache(ctx, user); cacheErr != nil {
			log.Printf("auth: Redis SetUserCache failed: %v", cacheErr)
		}
	}
	return user, nil
}

func (s *authService) ChangePassword(ctx context.Context, userID, oldPassword, newPassword string) error {
	if userID == "" || oldPassword == "" || newPassword == "" {
		return model.ErrInvalidCredentials
	}
	user, err := s.repo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return model.ErrInvalidCredentials
	}
	hash := user.PasswordHash
	if strings.HasPrefix(hash, "$2y$") {
		hash = "$2b$" + hash[4:]
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(oldPassword)); err != nil {
		return model.ErrInvalidCredentials
	}
	next, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
	if err != nil {
		return err
	}
	if err := s.repo.UpdatePassword(ctx, userID, string(next)); err != nil {
		return err
	}
	s.invalidateUserCache(ctx, userID)
	if s.cache != nil {
		_ = s.cache.DeleteAllSessionsForUser(ctx, userID)
		_ = s.cache.DeleteAllRefreshForUser(ctx, userID)
	}
	return nil
}

func (s *authService) UpdateNickname(ctx context.Context, userID, nickname string) error {
	if err := s.repo.UpdateNickname(ctx, userID, nickname); err != nil {
		return err
	}
	s.invalidateUserCache(ctx, userID)
	return nil
}

func (s *authService) UpdateRole(ctx context.Context, userID, role string) error {
	if !validRoles[role] {
		return fmt.Errorf("%w: %q", model.ErrInvalidRole, role)
	}
	if err := s.repo.UpdateRole(ctx, userID, role); err != nil {
		return err
	}
	s.invalidateUserCache(ctx, userID)
	// Revoke access only — keep refresh so FE 401 → refresh picks up new role (B).
	if s.cache != nil {
		if err := s.cache.DeleteAllSessionsForUser(ctx, userID); err != nil {
			log.Printf("auth: DeleteAllSessionsForUser failed: %v", err)
		}
	}
	return nil
}

func (s *authService) invalidateUserCache(ctx context.Context, userID string) {
	if s.cache == nil {
		return
	}
	if err := s.cache.InvalidateUserCache(ctx, userID); err != nil {
		log.Printf("auth: Redis InvalidateUserCache failed: %v", err)
	}
}

func (s *authService) GetUserScores(ctx context.Context, userID string) (map[string]int32, int32, error) {
	return s.repo.GetUserScores(ctx, userID)
}

func (s *authService) ListUsers(ctx context.Context, query string, limit, offset int) ([]*model.User, int64, error) {
	return s.repo.ListUsers(ctx, query, limit, offset)
}
