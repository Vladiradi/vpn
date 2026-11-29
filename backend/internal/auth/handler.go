package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/vpn-project/backend/internal/admins"
	"github.com/vpn-project/backend/internal/config"
	"github.com/vpn-project/backend/internal/users"
)

// SessionStore persists refresh-token rotation and revocation state.
type SessionStore interface {
	CreateSession(ctx context.Context, userID, refreshToken string, expiresAt time.Time) error
	RotateSession(ctx context.Context, userID, oldToken, newToken string, newExpiresAt time.Time) error
	RevokeSession(ctx context.Context, refreshToken string) error
}

// Handler provides HTTP handlers for authentication.
type Handler struct {
	cfg           *config.Config
	userRepo      *users.Repository
	adminRepo     *admins.Repository
	userTokens    *TokenService
	adminTokens   *TokenService
	userSessions  SessionStore
	adminSessions SessionStore
}

// NewHandler creates a new auth handler with separate customer and admin dependencies.
func NewHandler(
	cfg *config.Config,
	userRepo *users.Repository,
	adminRepo *admins.Repository,
	userTokens *TokenService,
	adminTokens *TokenService,
	userSessions SessionStore,
	adminSessions SessionStore,
) *Handler {
	return &Handler{
		cfg:           cfg,
		userRepo:      userRepo,
		adminRepo:     adminRepo,
		userTokens:    userTokens,
		adminTokens:   adminTokens,
		userSessions:  userSessions,
		adminSessions: adminSessions,
	}
}

// RegisterRequest represents a registration request.
type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// LoginRequest represents a login request.
type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// GoogleLoginRequest represents a Google login request.
type GoogleLoginRequest struct {
	IDToken string `json:"id_token"`
}

// TelegramLoginRequest represents a Telegram login request.
type TelegramLoginRequest struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	AuthDate  string `json:"auth_date"`
	Hash      string `json:"hash"`
}

// Register handles admin registration. Only the first admin can register this way.
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req RegisterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Email == "" || req.Password == "" {
		respondError(w, http.StatusBadRequest, "email and password required")
		return
	}

	if len(req.Password) < 8 {
		respondError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}

	ctx := r.Context()

	adminExists, err := h.adminRepo.Exists(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if adminExists {
		respondError(w, http.StatusForbidden, "admin already exists")
		return
	}

	hash, err := HashPassword(req.Password)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	admin, err := h.adminRepo.Create(ctx, req.Email, hash)
	if err != nil {
		respondError(w, http.StatusConflict, "email already registered")
		return
	}

	tokens, err := issueTokenPair(ctx, h.adminTokens, h.adminSessions, admin.ID, admin.Email, admins.RoleAdmin)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate tokens")
		return
	}

	respondJSON(w, http.StatusCreated, tokens)
}

// Login handles customer login.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Email == "" || req.Password == "" {
		respondError(w, http.StatusBadRequest, "email and password required")
		return
	}

	ctx := r.Context()

	user, err := h.userRepo.GetByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			respondError(w, http.StatusUnauthorized, "invalid credentials")
			return
		}
		respondError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if user.Role != users.RoleUser {
		respondError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if user.Status == users.StatusBlocked {
		respondError(w, http.StatusForbidden, "account blocked")
		return
	}

	if user.PasswordHash == nil {
		respondError(w, http.StatusUnauthorized, "use oauth or telegram login")
		return
	}

	valid, err := VerifyPassword(req.Password, *user.PasswordHash)
	if err != nil || !valid {
		respondError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	h.respondTokens(r.Context(), w, user)
}

// AdminLogin handles administrator login using only the admin database and token service.
func (h *Handler) AdminLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Email == "" || req.Password == "" {
		respondError(w, http.StatusBadRequest, "email and password required")
		return
	}

	admin, err := h.adminRepo.GetByEmail(r.Context(), req.Email)
	if err != nil {
		if errors.Is(err, admins.ErrAdminNotFound) {
			respondError(w, http.StatusUnauthorized, "invalid credentials")
			return
		}
		respondError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if admin.Status == admins.StatusBlocked {
		respondError(w, http.StatusForbidden, "account blocked")
		return
	}
	if admin.Status != admins.StatusActive {
		respondError(w, http.StatusForbidden, "account is not active")
		return
	}

	if admin.PasswordHash == nil {
		respondError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	valid, err := VerifyPassword(req.Password, *admin.PasswordHash)
	if err != nil || !valid {
		respondError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	tokens, err := issueTokenPair(r.Context(), h.adminTokens, h.adminSessions, admin.ID, admin.Email, admins.RoleAdmin)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate tokens")
		return
	}
	respondJSON(w, http.StatusOK, tokens)
}

// GoogleLogin handles Google OAuth login.
func (h *Handler) GoogleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.cfg.GoogleClientID == "" {
		respondError(w, http.StatusNotImplemented, "google auth not configured")
		return
	}

	var req GoogleLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.IDToken == "" {
		respondError(w, http.StatusBadRequest, "id_token required")
		return
	}

	gUser, err := VerifyGoogleIDToken(r.Context(), h.cfg.GoogleClientID, req.IDToken)
	if err != nil {
		log.Printf("google verification failed: %v", err)
		respondError(w, http.StatusUnauthorized, "invalid google token")
		return
	}

	ctx := r.Context()
	user, err := h.findOrCreateOAuthUser(ctx, gUser.Email, &gUser.ID, nil)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to process login")
		return
	}

	h.respondTokens(r.Context(), w, user)
}

// TelegramLogin handles Telegram Login Widget login.
func (h *Handler) TelegramLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.cfg.TelegramBotToken == "" {
		respondError(w, http.StatusNotImplemented, "telegram auth not configured")
		return
	}

	var req TelegramLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	data := map[string]string{
		"id":         jsonNumber(req.ID),
		"first_name": req.FirstName,
		"username":   req.Username,
		"auth_date":  req.AuthDate,
	}

	tUser, err := VerifyTelegramAuth(h.cfg.TelegramBotToken, data, req.Hash)
	if err != nil {
		log.Printf("telegram verification failed: %v", err)
		respondError(w, http.StatusUnauthorized, "invalid telegram data")
		return
	}

	ctx := r.Context()
	user, err := h.findOrCreateOAuthUser(ctx, "", nil, &tUser.ID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to process login")
		return
	}

	h.respondTokens(r.Context(), w, user)
}

func (h *Handler) findOrCreateOAuthUser(ctx context.Context, email string, googleID *string, telegramID *int64) (*users.User, error) {
	// 1. Try to find by google_id or telegram_id.
	if googleID != nil {
		if user, err := h.userRepo.GetByGoogleID(ctx, *googleID); err == nil {
			return user, nil
		}
	}
	if telegramID != nil {
		user, err := h.userRepo.GetByTelegramID(ctx, *telegramID)
		if err == nil {
			return user, nil
		}
		if !errors.Is(err, users.ErrUserNotFound) {
			return nil, err
		}

		// Telegram identities are only matched by their verified Telegram ID.
		return h.userRepo.CreateOAuth(ctx, telegramPlaceholderEmail(*telegramID), nil, telegramID, users.RoleUser)
	}

	// 2. Try to find by email and link Google IDs.
	user, err := h.userRepo.GetByEmail(ctx, email)
	if err == nil {
		if googleID != nil && user.GoogleID == nil {
			if err := h.userRepo.LinkGoogleID(ctx, user.ID, *googleID); err != nil {
				return nil, err
			}
		}
		return user, nil
	}
	if !errors.Is(err, users.ErrUserNotFound) {
		return nil, err
	}

	// 3. Create new user.
	return h.userRepo.CreateOAuth(ctx, email, googleID, nil, users.RoleUser)
}

func telegramPlaceholderEmail(telegramID int64) string {
	return "telegram_" + strconv.FormatInt(telegramID, 10) + "@telegram.invalid"
}

func (h *Handler) respondTokens(ctx context.Context, w http.ResponseWriter, user *users.User) {
	if user.Role != users.RoleUser {
		respondError(w, http.StatusForbidden, "customer access required")
		return
	}
	if user.Status != users.StatusActive {
		respondError(w, http.StatusForbidden, "account is not active")
		return
	}

	tokens, err := issueTokenPair(ctx, h.userTokens, h.userSessions, user.ID, user.Email, string(users.RoleUser))
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate tokens")
		return
	}

	respondJSON(w, http.StatusOK, tokens)
}

func issueTokenPair(
	ctx context.Context,
	tokenService *TokenService,
	sessions SessionStore,
	identityID, email, role string,
) (*TokenPair, error) {
	if tokenService == nil {
		return nil, errors.New("token service is not configured")
	}
	if sessions == nil {
		return nil, errors.New("refresh session store is not configured")
	}

	tokens, err := tokenService.GenerateTokenPair(identityID, email, role)
	if err != nil {
		return nil, err
	}
	claims, err := tokenService.ValidateRefreshToken(tokens.RefreshToken)
	if err != nil {
		return nil, err
	}
	if err := sessions.CreateSession(ctx, identityID, tokens.RefreshToken, claims.ExpiresAt.Time); err != nil {
		return nil, err
	}
	return tokens, nil
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// Refresh rotates a customer refresh token using the customer session store.
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	req, ok := decodeRefreshRequest(w, r)
	if !ok {
		return
	}

	claims, err := h.userTokens.ValidateRefreshToken(req.RefreshToken)
	if err != nil || claims.Role != string(users.RoleUser) {
		respondError(w, http.StatusUnauthorized, "invalid or expired refresh token")
		return
	}
	user, err := h.userRepo.GetByID(r.Context(), claims.UserID)
	if err != nil || user.Role != users.RoleUser || user.Status != users.StatusActive {
		respondError(w, http.StatusUnauthorized, "user is not active")
		return
	}

	tokens, err := rotateTokenPair(
		r.Context(), h.userTokens, h.userSessions,
		user.ID, user.Email, string(users.RoleUser), req.RefreshToken,
	)
	respondRotatedTokens(w, tokens, err)
}

// AdminRefresh rotates an admin refresh token using the admin session store.
func (h *Handler) AdminRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	req, ok := decodeRefreshRequest(w, r)
	if !ok {
		return
	}

	claims, err := h.adminTokens.ValidateRefreshToken(req.RefreshToken)
	if err != nil || claims.Role != admins.RoleAdmin {
		respondError(w, http.StatusUnauthorized, "invalid or expired refresh token")
		return
	}
	admin, err := h.adminRepo.GetByID(r.Context(), claims.UserID)
	if err != nil || admin.Status != admins.StatusActive {
		respondError(w, http.StatusUnauthorized, "admin is not active")
		return
	}

	tokens, err := rotateTokenPair(
		r.Context(), h.adminTokens, h.adminSessions,
		admin.ID, admin.Email, admins.RoleAdmin, req.RefreshToken,
	)
	respondRotatedTokens(w, tokens, err)
}

func rotateTokenPair(
	ctx context.Context,
	tokenService *TokenService,
	sessions SessionStore,
	identityID, email, role, oldToken string,
) (*TokenPair, error) {
	if tokenService == nil {
		return nil, errors.New("token service is not configured")
	}
	if sessions == nil {
		return nil, errors.New("refresh session store is not configured")
	}

	tokens, err := tokenService.GenerateTokenPair(identityID, email, role)
	if err != nil {
		return nil, err
	}
	newClaims, err := tokenService.ValidateRefreshToken(tokens.RefreshToken)
	if err != nil {
		return nil, err
	}
	if err := sessions.RotateSession(ctx, identityID, oldToken, tokens.RefreshToken, newClaims.ExpiresAt.Time); err != nil {
		return nil, err
	}
	return tokens, nil
}

func respondRotatedTokens(w http.ResponseWriter, tokens *TokenPair, err error) {
	if err != nil {
		if errors.Is(err, ErrInvalidRefreshSession) {
			respondError(w, http.StatusUnauthorized, "refresh session is revoked or expired")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to rotate refresh session")
		return
	}
	respondJSON(w, http.StatusOK, tokens)
}

// Logout revokes the supplied customer refresh token.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	logout(w, r, h.userSessions)
}

// AdminLogout revokes the supplied admin refresh token.
func (h *Handler) AdminLogout(w http.ResponseWriter, r *http.Request) {
	logout(w, r, h.adminSessions)
}

func logout(w http.ResponseWriter, r *http.Request, sessions SessionStore) {
	if r.Method != http.MethodPost {
		respondError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	req, ok := decodeRefreshRequest(w, r)
	if !ok {
		return
	}
	if sessions == nil {
		respondError(w, http.StatusInternalServerError, "refresh sessions are not configured")
		return
	}
	if err := sessions.RevokeSession(r.Context(), req.RefreshToken); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to revoke refresh session")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeRefreshRequest(w http.ResponseWriter, r *http.Request) (refreshRequest, bool) {
	var req refreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RefreshToken == "" {
		respondError(w, http.StatusBadRequest, "refresh_token required")
		return refreshRequest{}, false
	}
	return req, true
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

func jsonNumber(n int64) string {
	return strconv.FormatInt(n, 10)
}
