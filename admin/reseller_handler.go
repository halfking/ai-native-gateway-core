package admin

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Reseller 渠道商模型（W4.3）。
// TODO(production): 需建 resellers 表（id PK, name TEXT NOT NULL,
// contact_email TEXT, commission_rate NUMERIC(5,4), status TEXT DEFAULT 'active',
// created_at TIMESTAMPTZ, updated_at TIMESTAMPTZ）。
type Reseller struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	ContactEmail   string    `json:"contact_email"`
	CommissionRate float64   `json:"commission_rate"` // 0.0 - 1.0
	Status         string    `json:"status"`          // active, inactive
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// 内存存储（开发阶段）。生产部署前必须迁移到 PostgreSQL。
var (
	resellerStore   = make(map[string]*Reseller)
	resellerStoreMu sync.RWMutex
)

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
	resellerStoreMu.RLock()
	defer resellerStoreMu.RUnlock()

	list := make([]*Reseller, 0, len(resellerStore))
	for _, rs := range resellerStore {
		list = append(list, rs)
	}

	writeJSON(w, http.StatusOK, list)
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

	now := time.Now()
	rs := &Reseller{
		ID:             uuid.New().String(),
		Name:           strings.TrimSpace(req.Name),
		ContactEmail:   strings.TrimSpace(req.ContactEmail),
		CommissionRate: req.CommissionRate,
		Status:         req.Status,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	resellerStoreMu.Lock()
	resellerStore[rs.ID] = rs
	resellerStoreMu.Unlock()

	writeJSON(w, http.StatusOK, rs)
}

// GET /api/resellers/:id：获取渠道商详情。
func (h *Handler) getResellerDetail(w http.ResponseWriter, r *http.Request, id string) {
	resellerStoreMu.RLock()
	rs, exists := resellerStore[id]
	resellerStoreMu.RUnlock()

	if !exists {
		http.Error(w, "Reseller not found", http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, rs)
}

// PUT /api/resellers/:id：更新渠道商（整单替换）。
func (h *Handler) updateReseller(w http.ResponseWriter, r *http.Request, id string) {
	resellerStoreMu.Lock()
	defer resellerStoreMu.Unlock()

	rs, exists := resellerStore[id]
	if !exists {
		http.Error(w, "Reseller not found", http.StatusNotFound)
		return
	}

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

	rs.Name = strings.TrimSpace(req.Name)
	rs.ContactEmail = strings.TrimSpace(req.ContactEmail)
	rs.CommissionRate = req.CommissionRate
	rs.Status = req.Status
	rs.UpdatedAt = time.Now()

	writeJSON(w, http.StatusOK, rs)
}
