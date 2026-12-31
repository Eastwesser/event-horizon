package handler

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Eastwesser/event-horizon/services/auth/internal/converter"
	"github.com/Eastwesser/event-horizon/services/auth/internal/model"
	"github.com/Eastwesser/event-horizon/services/auth/internal/service"
	pb "github.com/Eastwesser/event-horizon/services/auth/proto"
)

type AuthHandler struct {
	pb.UnimplementedAuthServiceServer
	authService service.AuthService
}

func NewAuthHandler(authService service.AuthService) *AuthHandler {
	return &AuthHandler{
		authService: authService,
	}
}

func (h *AuthHandler) Register(ctx context.Context, req *pb.RegisterRequest) (*pb.RegisterResponse, error) {
	if err := validateCredentials(req.Email, req.Password); err != nil {
		return nil, err
	}
	// Public registration always creates role=user (Wave 3: author via approval only).
	roleHint := strings.TrimSpace(req.Role)
	if roleHint != "" && roleHint != "user" {
		return nil, status.Error(codes.InvalidArgument, "public registration only allows role=user")
	}

	userID, role, err := h.authService.Register(ctx, req.Email, req.Password, "user")
	if err != nil {
		if errors.Is(err, model.ErrInvalidRole) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}

	return &pb.RegisterResponse{
		UserId:  userID,
		Email:   req.Email,
		Success: true,
		Message: "user registered successfully",
		Role:    role,
	}, nil
}

func (h *AuthHandler) Login(ctx context.Context, req *pb.LoginRequest) (*pb.LoginResponse, error) {
	if err := validateCredentials(req.Email, req.Password); err != nil {
		return nil, err
	}

	pair, err := h.authService.Login(ctx, req.Email, req.Password)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}

	return &pb.LoginResponse{
		AccessToken:  pair.AccessToken,
		RefreshToken: pair.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    pair.ExpiresIn,
		UserId:       pair.UserID,
		Email:        req.Email,
		Role:         pair.Role,
	}, nil
}

func (h *AuthHandler) RefreshToken(ctx context.Context, req *pb.RefreshTokenRequest) (*pb.RefreshTokenResponse, error) {
	if req.GetRefreshToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "refresh_token required")
	}
	pair, err := h.authService.RefreshToken(ctx, req.RefreshToken)
	if errors.Is(err, model.ErrSessionStoreUnavailable) {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}
	return &pb.RefreshTokenResponse{
		AccessToken:  pair.AccessToken,
		RefreshToken: pair.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    pair.ExpiresIn,
		UserId:       pair.UserID,
		Role:         pair.Role,
	}, nil
}

func (h *AuthHandler) Whoami(ctx context.Context, req *pb.WhoamiRequest) (*pb.WhoamiResponse, error) {
	if req.GetAccessToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "access_token required")
	}
	user, err := h.authService.Whoami(ctx, req.AccessToken)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if user == nil {
		return nil, status.Error(codes.NotFound, "user not found")
	}
	return &pb.WhoamiResponse{
		UserId:   user.ID,
		Email:    user.Email,
		Role:     user.Role,
		Nickname: user.Nickname,
	}, nil
}

func (h *AuthHandler) ValidateToken(ctx context.Context, req *pb.ValidateTokenRequest) (*pb.ValidateTokenResponse, error) {
	if req.Token == "" {
		return nil, status.Error(codes.InvalidArgument, "token required")
	}

	userID, email, role, err := h.authService.ValidateToken(ctx, req.Token)
	if errors.Is(err, model.ErrSessionStoreUnavailable) {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if err != nil {
		return &pb.ValidateTokenResponse{Valid: false}, nil
	}

	return &pb.ValidateTokenResponse{
		Valid:     true,
		UserId:    userID,
		Email:     email,
		Role:      role,
		ExpiresAt: 0, // можно добавить из claims
	}, nil
}

func (h *AuthHandler) Logout(ctx context.Context, req *pb.LogoutRequest) (*pb.LogoutResponse, error) {
	if req.Token == "" {
		return nil, status.Error(codes.InvalidArgument, "token required")
	}
	if err := h.authService.Logout(ctx, req.Token); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pb.LogoutResponse{Success: true}, nil
}

func (h *AuthHandler) GetUser(ctx context.Context, req *pb.GetUserRequest) (*pb.GetUserResponse, error) {
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id required")
	}

	user, err := h.authService.GetUser(ctx, req.UserId)
	if err != nil {
		return nil, status.Error(codes.NotFound, err.Error())
	}

	bestScores, totalScore, err := h.authService.GetUserScores(ctx, req.UserId)
	if err != nil {
		bestScores = make(map[string]int32)
		totalScore = 0
	}

	return converter.UserToProtoWithScores(user, bestScores, totalScore), nil
}

func (h *AuthHandler) UpdateNickname(ctx context.Context, req *pb.UpdateNicknameRequest) (*pb.UpdateNicknameResponse, error) {
	err := h.authService.UpdateNickname(ctx, req.UserId, req.Nickname)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pb.UpdateNicknameResponse{Success: true, Message: "nickname updated"}, nil
}

// UpdateRole меняет роль пользователя. Проверка "запрос делает admin" — на стороне Gateway.
func (h *AuthHandler) UpdateRole(ctx context.Context, req *pb.UpdateRoleRequest) (*pb.UpdateRoleResponse, error) {
	if req.UserId == "" || req.Role == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id and role required")
	}
	if err := h.authService.UpdateRole(ctx, req.UserId, req.Role); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pb.UpdateRoleResponse{Success: true, Message: "role updated"}, nil
}

func (h *AuthHandler) ListUsers(ctx context.Context, req *pb.ListUsersRequest) (*pb.ListUsersResponse, error) {
	limit := req.GetLimit()
	if limit <= 0 {
		limit = 50
	}
	offset := req.GetOffset()
	if offset < 0 {
		offset = 0
	}

	// 🔒 Защита от DoS: не даём передать слишком длинный поисковый запрос
	query := req.GetQuery()
	if len(query) > 100 {
		return nil, status.Error(codes.InvalidArgument, "query too long (max 100 characters)")
	}
	/*
		Мы говорим клиенту: «Ты передал слишком длинную строку, это невалидный запрос». 
		Это правильно с точки зрения API.
	*/

	users, total, err := h.authService.ListUsers(ctx, query, int(limit), int(offset))
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}

	out := make([]*pb.ListUserEntry, 0, len(users))
	for _, u := range users {
		created := ""
		if !u.CreatedAt.IsZero() {
			created = u.CreatedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, &pb.ListUserEntry{
			UserId:    u.ID,
			Email:     u.Email,
			Role:      u.Role,
			Nickname:  u.Nickname,
			CreatedAt: created,
		})
	}
	return &pb.ListUsersResponse{Users: out, Total: total}, nil
}

func (h *AuthHandler) ChangePassword(ctx context.Context, req *pb.ChangePasswordRequest) (*pb.ChangePasswordResponse, error) {
	if req.GetUserId() == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id required")
	}
	if err := validateCredentials("user@example.com", req.GetOldPassword()); err != nil {
		return nil, err
	}
	if err := validateCredentials("user@example.com", req.GetNewPassword()); err != nil {
		return nil, err
	}
	if err := h.authService.ChangePassword(ctx, req.GetUserId(), req.GetOldPassword(), req.GetNewPassword()); err != nil {
		if errors.Is(err, model.ErrInvalidCredentials) {
			return nil, status.Error(codes.Unauthenticated, "invalid credentials")
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pb.ChangePasswordResponse{Success: true, Message: "password updated"}, nil
}

// validateCredentials mirrors intended protoc-gen-validate rules for Login/Register
// (email format, password min_len=8, max_len=128) until .pb.validate.go is generated.
func validateCredentials(email, password string) error {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return status.Error(codes.InvalidArgument, "email and password required")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return status.Error(codes.InvalidArgument, "invalid email")
	}
	n := utf8.RuneCountInString(password)
	if n < 8 || n > 128 {
		return status.Error(codes.InvalidArgument, "password must be 8-128 characters")
	}
	return nil
}
