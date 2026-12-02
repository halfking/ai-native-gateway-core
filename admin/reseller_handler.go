package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Reseller 渠道商模型（W4.3 渠道商门户）。
// 对应数据库表 public.resellers（见 sql/migrations/startup/999e_resellers_table.sql）。
type Reseller struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	ContactEmail   string    `json:"contact_email"`
	CommissionRate float64   `json:"commission_rate"` // 0.0 - 1.0
	Status         string    `json:"status"`          // active, inactive
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// resellerDB 是渠道商 CRUD 的读写查询面（W4.3）。刻意保持窄接口
// （QueryRow + Query + Exec）：db 字段是具体 *pgxpool.Pool，单测里注入不了
// pgxmock ⇒ 按 usersDB / teamGuardDB 的同款范式开窄口。nil ⇒ 用 h.db。
type resellerDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

func (h *Handler) handleResellers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listResellers(w, r)
	case http.MethodPost:
		h.createReseller(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleResellerDetail(w http.ResponseWriter, r *http.Request) {
	// /api/resellers/:id
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/resellers/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, "Reseller ID required", http.StatusBadRequest)
		return
	}
	id := parts[0]

	switch r.Method {
	case http.MethodGet:
		h.getResellerDetail(w, r, id)
	case http.MethodPut:
		h.updateReseller(w, r, id)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// GET /api/resellers：列出所有渠道商。
func (h *Handler) listResellers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	db := h.getResellerDB()

	rows, err := db.Query(ctx, `
		SELECT id, name, contact_email, commission_rate, status, created_at, updated_at
		FROM public.resellers
		ORDER BY created_at DESC
	`)
	if err != nil {
		writeInternalErrStr(w, "Failed to query resellers", err)
		return
	}
	defer rows.Close()

	list := []*Reseller{}
	for rows.Next() {
		var rs Reseller
		if err := rows.Scan(
			&rs.ID,
			&rs.Name,
			&rs.ContactEmail,
			&rs.CommissionRate,
			&rs.Status,
			&rs.CreatedAt,
			&rs.UpdatedAt,
		); err != nil {
			writeInternalErrStr(w, "Failed to scan reseller row", err)
			return
		}
		list = append(list, &rs)
	}

	if err := rows.Err(); err != nil {
		writeInternalErrStr(w, "Failed to iterate reseller rows", err)
		return
	}

	writeJSON(w, http.StatusOK, list)
}

// getResellerDB 返回渠道商 DB 查询面（nil 注入面 → 用 h.db）。
func (h *Handler) getResellerDB() resellerDB {
	if h.resellerDB != nil {
		return h.resellerDB
	}
	return h.db
}

// POST /api/resellers：创建渠道商。
func (h *Handler) createReseller(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string  `json:"name"`
		ContactEmail   string  `json:"contact_email"`
		CommissionRate float64 `json:"commission_rate"`
		Status         string  `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// 校验
	if strings.TrimSpace(req.Name) == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	if req.ContactEmail != "" && !emailRegex.MatchString(req.ContactEmail) {
		http.Error(w, "Invalid email format", http.StatusBadRequest)
		return
	}
	if req.CommissionRate < 0 || req.CommissionRate > 1 {
		http.Error(w, "commission_rate must be between 0 and 1", http.StatusBadRequest)
		return
	}
	if req.Status == "" {
		req.Status = "active"
	}
	if req.Status != "active" && req.Status != "inactive" {
		http.Error(w, "status must be active or inactive", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	db := h.getResellerDB()

	now := time.Now()
	id := uuid.New().String()
	name := strings.TrimSpace(req.Name)
	email := strings.TrimSpace(req.ContactEmail)

	_, err := db.Exec(ctx, `
		INSERT INTO public.resellers (id, name, contact_email, commission_rate, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, id, name, email, req.CommissionRate, req.Status, now, now)
	if err != nil {
		// ★ 写路径 ⇒ 写形态 helper（★ 形状与 writeInternalErr 逐字相同：★ 都是
		// ★ 嵌套 JSON ★）⇒ ★ 只换状态码语义：★ 写超时不得标成 503「可重试」
		// ★ ⇒ 503 会诱导客户端重试一次可能已提交的非幂等写。
		writeInternalWriteErr(w, "Failed to create reseller", err)
		return
	}

	rs := &Reseller{
		ID:             id,
		Name:           name,
		ContactEmail:   email,
		CommissionRate: req.CommissionRate,
		Status:         req.Status,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	writeJSON(w, http.StatusOK, rs)
}

// GET /api/resellers/:id：获取渠道商详情。
func (h *Handler) getResellerDetail(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	db := h.getResellerDB()

	var rs Reseller
	err := db.QueryRow(ctx, `
		SELECT id, name, contact_email, commission_rate, status, created_at, updated_at
		FROM public.resellers
		WHERE id = $1
	`, id).Scan(
		&rs.ID,
		&rs.Name,
		&rs.ContactEmail,
		&rs.CommissionRate,
		&rs.Status,
		&rs.CreatedAt,
		&rs.UpdatedAt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Reseller not found", http.StatusNotFound)
		return
	}
	if err != nil {
		writeInternalErrStr(w, "Failed to query reseller", err)
		return
	}

	writeJSON(w, http.StatusOK, &rs)
}

// PUT /api/resellers/:id：更新渠道商（整单替换）。
func (h *Handler) updateReseller(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	db := h.getResellerDB()

	var req struct {
		Name           string  `json:"name"`
		ContactEmail   string  `json:"contact_email"`
		CommissionRate float64 `json:"commission_rate"`
		Status         string  `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// 校验（同 create）
	if strings.TrimSpace(req.Name) == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	if req.ContactEmail != "" && !emailRegex.MatchString(req.ContactEmail) {
		http.Error(w, "Invalid email format", http.StatusBadRequest)
		return
	}
	if req.CommissionRate < 0 || req.CommissionRate > 1 {
		http.Error(w, "commission_rate must be between 0 and 1", http.StatusBadRequest)
		return
	}
	if req.Status != "active" && req.Status != "inactive" {
		http.Error(w, "status must be active or inactive", http.StatusBadRequest)
		return
	}

	now := time.Now()
	name := strings.TrimSpace(req.Name)
	email := strings.TrimSpace(req.ContactEmail)

	tag, err := db.Exec(ctx, `
		UPDATE public.resellers
		SET name = $2, contact_email = $3, commission_rate = $4, status = $5, updated_at = $6
		WHERE id = $1
	`, id, name, email, req.CommissionRate, req.Status, now)

	if err != nil {
		// ★ 写路径 ⇒ 写形态 helper（★ 形状逐字不变 ★）⇒ ★ 写超时落 500、
		// ★ 不承诺可重试 ⇒ ★ 不诱导客户端重试已提交的非幂等写。
		writeInternalWriteErr(w, "Failed to update reseller", err)
		return
	}

	if tag.RowsAffected() == 0 {
		http.Error(w, "Reseller not found", http.StatusNotFound)
		return
	}

	// 返回更新后的数据（重新查询确保一致性）
	var rs Reseller
	err = db.QueryRow(ctx, `
		SELECT id, name, contact_email, commission_rate, status, created_at, updated_at
		FROM public.resellers
		WHERE id = $1
	`, id).Scan(
		&rs.ID,
		&rs.Name,
		&rs.ContactEmail,
		&rs.CommissionRate,
		&rs.Status,
		&rs.CreatedAt,
		&rs.UpdatedAt,
	)
	if err != nil {
		writeInternalErrStr(w, "Failed to query updated reseller", err)
		return
	}

	writeJSON(w, http.StatusOK, &rs)
}
