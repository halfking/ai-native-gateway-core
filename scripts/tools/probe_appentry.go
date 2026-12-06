//go:build ignore

// probe_appentry.go —— ★ 只读探测：★ 在目标机上签一张【★ legacy 登录 JWT ★】
// 再打本机 /api/auth/app-entry?app=freellmapi ★
//
// ★ ★★ 为什么是【★ legacy JWT ★】而不是共享密钥票 ★★ ★★
//
//	★ `handleAppEntry`（admin/app_token.go:242）要的是 `GetAuthContext(r)` ⇒ ★
//
// ★ ★ 也就是【★ 已被认证的会话 ★】★ ⇒ ★ 而它挂在 `admin(...)` 中间件后面 ★
// ★ ★ ⇒ 中间件（admin/auth.go:88）走 `identity.Verify(tok, legacyAdapter(...))` ★
// ★ ★ ⇒ ★ ★ 而共享密钥路径（multi_issuer）拿到的是【★ 字符串 UserID ★】★
// ★ ★   ⇒ `p.UserID > 0` 不成立 ⇒ ★ ⇒ **被拒** ★ ★
// ★ ★ ⇒ ★ ★ **只有 legacy 路径能用**（★ `LLM_GATEWAY_SECRET_KEY` 签的票 ★）★★ ★ ★
//
// ★ 设计要点（★ 每条都是纪律 ★）：
//
//	★ ① **不手搓 JWT** ⇒ ★ ★ 用仓内 `admin.SignToken`（★ 与网关同构 ★）★
//
// ★ ② **密钥不出机器** ⇒ ★ ★ 密钥只从目标机本地 env 读、★ 程序在目标机上运行 ★
//
//	★ ③ **只读**：★ 只发一个 GET、★ 不改任何配置 ★
//	★ ④ **不猜 audience**：★ app-entry 内部自己按 app 定义签发、★ 本程序不碰 ★
//
// ★ ★★ 而【★ 依赖边界（★ 诚实登记 ★】★★ ★：★ 本程序【★ 依赖 `admin` 包 ★】（★ ★ 为的是用仓内
// ★ `admin.SignToken`、★ 保证与网关【★ 签发侧完全同构 ★】★）⇒ ★ ⇒ ★ **⇒ ★★ 当 `admin` 包本身
// ★ 编译不过时、★ 本工具【★ 也编不过 ★】★★ ⇒ ★ ⇒ ★ ★ ⇒ **这是【★ 有意的取舍 ★】★★：★ ★ 「★ 同构 ★」
// ★ 比「★ 独立可编译 ★」更要紧 ★ ★ ⇒ ★ ⇒ ★ （★ ★ 而【★ 它是 `//go:build ignore` 的单文件 ★】⇒ ★ ⇒ ★
// ★ **⇒ ★★ 它【★ 不进 `go build ./...` ★】★ ⇒ ★ ⇒ ★ **⇒ ★★ 【★ 主构建不受它影响 ★】★★
//
// ★ ★ 用法：★ `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o probe ./scripts/tools/probe_appentry.go` ★ ★
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/kaixuan/llm-gateway-go/admin"
)

func main() {
	port := "8781"
	if len(os.Args) > 1 {
		port = os.Args[1]
	}
	userID := 1
	if len(os.Args) > 2 {
		if v, err := strconv.Atoi(os.Args[2]); err == nil && v > 0 {
			userID = v
		}
	}
	username := "probe"
	if len(os.Args) > 3 {
		username = os.Args[3]
	}
	role := "user"
	if len(os.Args) > 4 {
		role = os.Args[4]
	}
	tenant := "default"
	if len(os.Args) > 5 {
		tenant = os.Args[5]
	}

	secretKey := os.Getenv("LLM_GATEWAY_SECRET_KEY")
	if secretKey == "" {
		fmt.Println("NO_SECRET_KEY")
		os.Exit(3)
	}

	// ★ 与仓内登录路径同形：★ role 必须在 supportedRole 列表内
	// ★ （identity/verifier.go:198 ⇒ user / tenant_admin / super_admin）★
	tok, _, err := admin.SignToken(userID, tenant, username, role, secretKey, false)
	if err != nil {
		fmt.Printf("SIGN_ERROR: %v\n", err)
		os.Exit(4)
	}

	url := fmt.Sprintf("http://127.0.0.1:%s/api/auth/app-entry?app=freellmapi", port)
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)

	// ★ 不跟随重定向 ⇒ ★ 要看 302 的 Location 与 Set-Cookie ★
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       15 * time.Second,
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("REQUEST_ERROR: %v\n", err)
		os.Exit(5)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	fmt.Printf("HTTP=%d LOCATION=%q SETCOOKIE=%q BODY=%s\n",
		resp.StatusCode,
		resp.Header.Get("Location"),
		resp.Header.Get("Set-Cookie"),
		string(body))
}
