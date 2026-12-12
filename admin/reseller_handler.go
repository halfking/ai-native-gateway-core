package admin

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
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
	// ★ ★★ **角色闸门**（★ 2026-12-02 审计轮实锤的真缺陷 ★★）：
	//   `admin(...)` 包装**只做认证**、**不做角色判定**
	//   （admin/auth.go 的 AdminMiddleware 明文如此 ⇒ admin/users.go:456 也有
	//   同款明文）⇒ ★★ 而渠道商是**平台级**对象（resellers 表**没有 tenant_id**
	//   ⇒ 列表返回**全平台**每一行；含 commission_rate 等财务字段）
	//   ⇒ ⇒ ★★ 若不加角色闸门 ⇒ **任何登录用户**（role=user）都能
	//   读/写全平台渠道商与佣金率 ★★ ⇒ ★ 这是越权（水平+垂直）★★
	//   ⇒ ★★ 故：与同类管理面同款 ⇒ 走 requireUserManager ★★
	//   （admin/users.go:372 / admin/keys.go:222 同款纪律）
	if !requireUserManager(w, r) {
		return
	}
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
	// ★ 同上：平台级对象的详情面**同样要角色闸门** ★
	if !requireUserManager(w, r) {
		return
	}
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

// resellerDBOr503 取 DB 面；**没有 DB 时回 503 并返回 false**。
//
// ★ 与仓内既有纪律同款：admin/keys.go:1475 遇 db==nil ⇒ 回 503
//   「database not configured」⇒ ★ 不 panic、不假装成功 ★
func (h *Handler) resellerDBOr503(w http.ResponseWriter) (resellerDB, bool) {
	db := h.getResellerDB()
	if db == nil {
		http.Error(w, "database not configured", http.StatusServiceUnavailable)
		return nil, false
	}
	return db, true
}

// GET /api/resellers：列出所有渠道商。
func (h *Handler) listResellers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	db, ok := h.resellerDBOr503(w)
	if !ok {
		return
	}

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

	respPkg.WriteJSON(w, http.StatusOK, list)
}

// getResellerDB 返回渠道商 DB 查询面（nil 注入面 → 用 h.db）。
func (h *Handler) getResellerDB() resellerDB {
	if h.resellerDB != nil {
		return h.resellerDB
	}
	// ★ ★★ **typed-nil 陷阱**（★ 2026-12-02 审计轮实锤的真缺陷 ★★）：
	//   `return h.db`（h.db 是 *pgxpool.Pool）⇒ ★ h.db == nil 时返回的是
	//   「**装着 nil 指针的非 nil 接口**」⇒ ⇒ ★ 调用方的 `db == nil` 判据
	//   **恒为 false** ⇒ ⇒ ★ pgxpool.(*Pool).Query → Acquire → **解引用 nil
	//   接收者 ⇒ panic** ★（cmd/gateway/main.go 在 DB 不可达时把 adminDB
	//   置 nil ⇒ 该形态**可达**；且 legacy session JWT 在 db==nil 时仍能认证
	//   ⇒ admin/auth.go:105 ⇒ ⇒ **这条路径真的能被外部打进来**）
	//   ⇒ ★★ 故：显式判 h.db == nil ⇒ 返回真正的 nil 接口 ★★
	if h.db == nil {
		return nil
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
	// ★ 走仓内统一的 readJSON（★ 2026-12-02 审计轮真缺陷 ★）：
	//   裸 json.NewDecoder(r.Body) **不限体积** ⇒ 大包会被整个读进内存
	//   ⇒ ★ 而 readJSON 带 2 MiB 上限（admin/handler.go 的 maxAdminBodySize）
	//   ⇒ ★★ 全仓 25+ 个 admin 处理器都用它 ⇒ 本面不该是例外 ★★
	if err := readJSON(r, &req); err != nil {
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
	db, ok := h.resellerDBOr503(w)
	if !ok {
		return
	}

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

	respPkg.WriteJSON(w, http.StatusOK, rs)
}

// GET /api/resellers/:id：获取渠道商详情。
func (h *Handler) getResellerDetail(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	db, ok := h.resellerDBOr503(w)
	if !ok {
		return
	}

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

	respPkg.WriteJSON(w, http.StatusOK, &rs)
}

// PUT /api/resellers/:id：更新渠道商（整单替换）。
func (h *Handler) updateReseller(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	db, ok := h.resellerDBOr503(w)
	if !ok {
		return
	}

	var req struct {
		Name           string  `json:"name"`
		ContactEmail   string  `json:"contact_email"`
		CommissionRate float64 `json:"commission_rate"`
		Status         string  `json:"status"`
	}
	// ★ 走仓内统一的 readJSON（★ 2026-12-02 审计轮真缺陷 ★）：
	//   裸 json.NewDecoder(r.Body) **不限体积** ⇒ 大包会被整个读进内存
	//   ⇒ ★ 而 readJSON 带 2 MiB 上限（admin/handler.go 的 maxAdminBodySize）
	//   ⇒ ★★ 全仓 25+ 个 admin 处理器都用它 ⇒ 本面不该是例外 ★★
	if err := readJSON(r, &req); err != nil {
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

	respPkg.WriteJSON(w, http.StatusOK, &rs)
}
