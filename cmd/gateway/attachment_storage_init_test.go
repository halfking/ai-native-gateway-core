// Package main — attachment_storage_init_test.go
//
// initAttachmentStorage 的 boot 接线单测，2026-07-15 (Phase 3D)
//
// 覆盖矩阵：
//   - 未设置 LLM_GATEWAY_STORAGE_TYPE → filesystem（旧默认行为）
//   - 设置为 "filesystem" / "local" / "fs" → filesystem（兼容旧值）
//   - 设置为 "oss" / "s3" / "minio" / "cloudreve" → 走对应后端构造路径
//   - 设置为 typo / 不识别的 type → Warn + 退化到 filesystem（不阻塞）
//   - 配置校验失败（缺 BucketName 等）→ Warn + 退化到 filesystem
//   - LLM_GATEWAY_ATTACHMENT_MAX_SIZE 在所有路径都生效
//
// 启动期的失败（WARN) 一致：不阻塞 gateway 启动。
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/attachments"
)

func TestInitAttachmentStorage_DefaultIsFilesystem(t *testing.T) {
	// Save+restore env, then clear any storage-related vars.
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	// ★★★ 真修、★ 不按平台名跳过（★ 2026-12-04 L331 轮 ★）★★
	//
	// ★ 原断言写死了 POSIX 路径形态：`got != "/tmp/foo"` ⇒ ★ Windows 上
	//   `NewStorage` 内部的 `filepath.Abs("/tmp/foo")` 会把它规范化成
	//   `C:\tmp\foo` ⇒ ⇒ **断言必红** ★
	// ★ ⇒ ★ **那是【断言本身写错】、★ 不是【环境限制】** ★
	//   ⇒ ★ **正解是修断言**、★ **不是跳过** ★（★ 跳过＝把真缺陷藏起来 ★）
	// ★ ⇒ ★ 修法＝**与被测代码同款地比绝对路径**：★
	//   ★ `attachments.NewStorage` 的实际语义就是 `filepath.Abs(baseDir)` ★
	//   ★ ⇒ ★ 期望值也用 `filepath.Abs` 求一遍 ★ ⇒ ★ **两个平台都真跑且真绿** ★
	//
	// ★ 另：★ 原来硬编码的 `/tmp/foo` 会**真的在磁盘上建目录** ⇒ ★ 改用
	//   `t.TempDir()`（★ 自动清理、★ 不污染本机 ★）。
	baseDir := t.TempDir()
	wantAbs, err := filepath.Abs(baseDir)
	if err != nil {
		t.Fatalf("filepath.Abs(%q)：%v", baseDir, err)
	}

	storage, backendType := initAttachmentStorage(baseDir)
	if backendType != "filesystem" {
		t.Errorf("backendType = %q, want filesystem", backendType)
	}
	if storage == nil {
		t.Fatal("storage = nil, expected a LocalStorageBackend")
	}
	if got := storage.BaseDir(); got != wantAbs {
		t.Errorf("BaseDir = %q, want %q（★ filepath.Abs 规范化后的绝对路径 ★）", got, wantAbs)
	}
}

func TestInitAttachmentStorage_LocalAliases(t *testing.T) {
	aliases := []string{"filesystem", "local", "fs", "FILESYSTEM", "Local"}
	for _, alias := range aliases {
		t.Run(alias, func(t *testing.T) {
			clearStorageEnv(t)
			defer restoreStorageEnv(t)
			t.Setenv("LLM_GATEWAY_STORAGE_TYPE", alias)

			storage, backendType := initAttachmentStorage("/tmp/foo")
			if backendType != "filesystem" {
				t.Errorf("backendType for alias %q = %q, want filesystem", alias, backendType)
			}
			if storage == nil {
				t.Errorf("storage nil for alias %q", alias)
			}
		})
	}
}

func TestInitAttachmentStorage_UnknownTypeFallsBack(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)
	t.Setenv("LLM_GATEWAY_STORAGE_TYPE", "s3nuba") // typo of "s3"

	storage, backendType := initAttachmentStorage("/tmp/foo")
	if backendType != "filesystem" {
		t.Errorf("backendType for typo = %q, want filesystem", backendType)
	}
	if storage == nil {
		t.Fatal("storage should fall back to filesystem, not nil")
	}
}

// TestInitAttachmentStorage_BackendHealthCheckDoesNotCrash verifies that
// boot-path does NOT block when an opt-in backend is **reachable enough to
// construct but unreachable at runtime**. The health-check failure is logged
// as a Warn and the storage object is still returned to the rest of the boot
// path.
//
// ★ 2026-12-16 P0-2 语义修订：
//
//	**构造失败**（后端在二进制里不存在 / 配置缺失）现在**默认 fail-fast**
//	（不启动）—— 因为那意味着运维显式要求的共享后端**根本没生效**，
//	静默退化成节点私有会让「多副本共享附件」悄悄失效。
//	**健康检查失败**（后端构造成功、只是此刻连不上）仍然**只 warn 不阻塞**
//	—— 那是暂时性问题，起不来网关的后果更大。
//
// ⇒ 这条测试现在用「后端可构造」的形态（cloudreve_storage tag 下）测；
//
//	无 tag 的构建由 TestInitAttachmentStorage_MissingBackendFailsFast 覆盖。
func TestInitAttachmentStorage_BackendHealthCheckDoesNotCrash(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	t.Setenv("LLM_GATEWAY_STORAGE_TYPE", "cloudreve")
	t.Setenv("LLM_GATEWAY_CLOUDREVE_BASE_URL", "http://127.0.0.1:1") // refused
	t.Setenv("LLM_GATEWAY_CLOUDREVE_USERNAME", "u")
	t.Setenv("LLM_GATEWAY_CLOUDREVE_PASSWORD", "p")

	// 无 cloudreve_storage tag 时后端构造不出来 ⇒ 新契约是 fail-fast ⇒
	// 这条测试**只在带 tag 的构建**下成立（无 tag 时由
	// TestInitAttachmentStorage_MissingBackendFailsFast 覆盖）。
	if !cloudreveBackendAvailable() {
		t.Skip("当前构建不含 cloudreve_storage tag ⇒ 后端不可构造（由 fail-fast 契约覆盖）")
	}

	storage, _ := initAttachmentStorage("/tmp/foo")

	// 后端构造成功但健康检查失败 ⇒ storage 非 nil ⇒ 网关仍能起。
	if storage == nil {
		t.Error("storage = nil; expected boot to continue with a backend (health check failed but boot continued)")
	}
}

// TestInitAttachmentStorage_MissingBackendFailsFast 是 P0-2 的**核心契约门**。
//
// ★ 钉的行为：显式 opt-in 的后端**构造失败**时，网关**拒绝启动**
//
//	（除非 LLM_GATEWAY_ATTACHMENT_ALLOW_FALLBACK=true 显式允许退化）。
//
// ★ 为什么必须有这条（真实事故链）：
//
//	二进制没带 storage_s3 tag ⇒ NewS3StorageBackend 返回 stub 错误 ⇒
//	原本的「warn + 退化到本地磁盘」让运维**配好了却没生效**且界面无报错
//	⇒ 多副本下附件仍是节点私有 ⇒ 正是本轮要修的正确性问题。
//
// ★ 怎么测：initAttachmentStorage 在 fail-fast 分支调用 os.Exit(1)
//
//	⇒ 不能在同进程里直接测 ⇒ 改为**测子进程**：跑一个只做这件事的 helper
//	子进程，断言它以非零码退出。
func TestInitAttachmentStorage_MissingBackendFailsFast(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	t.Setenv("LLM_GATEWAY_STORAGE_TYPE", "cloudreve")
	t.Setenv("LLM_GATEWAY_CLOUDREVE_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("LLM_GATEWAY_CLOUDREVE_USERNAME", "u")
	t.Setenv("LLM_GATEWAY_CLOUDREVE_PASSWORD", "p")
	// 不设 ALLOW_FALLBACK ⇒ 默认不允许退化。

	if cloudreveBackendAvailable() {
		t.Skip("当前构建含 cloudreve_storage tag ⇒ 后端可构造（构造失败分支由 stub 构建覆盖）")
	}

	// 子进程：跑本测试自身的一个子命令，触发 initAttachmentStorage 的 fail-fast。
	cmd := exec.Command(os.Args[0], "-test.run=TestInitAttachmentStorage_FailFastHelperProcess")
	cmd.Env = append(os.Environ(),
		"LLM_GATEWAY_STORAGE_TYPE=cloudreve",
		"LLM_GATEWAY_CLOUDREVE_BASE_URL=http://127.0.0.1:1",
		"LLM_GATEWAY_CLOUDREVE_USERNAME=u",
		"LLM_GATEWAY_CLOUDREVE_PASSWORD=p",
		"LLM_GATEWAY_ATTACHMENT_FALLBACK_HELPER=1",
	)
	out, err := cmd.CombinedOutput()

	if err == nil {
		t.Fatalf("★ 后端构造失败时必须拒绝启动（★ 实际子进程成功退出，输出：%s）", out)
	}
	if !strings.Contains(string(out), "refusing to start") {
		t.Fatalf("★ 失败日志必须点明「拒绝启动」：%s", out)
	}
}

// TestInitAttachmentStorage_FailFastHelperProcess 是上面那条门用的子进程 helper。
// 它只在 LLM_GATEWAY_ATTACHMENT_FALLBACK_HELPER=1 时执行真正的初始化。
func TestInitAttachmentStorage_FailFastHelperProcess(t *testing.T) {
	if os.Getenv("LLM_GATEWAY_ATTACHMENT_FALLBACK_HELPER") != "1" {
		t.Skip("仅作为子进程 helper")
	}
	initAttachmentStorage("/tmp/foo")
	// ★ 若走到这里说明没有 fail-fast ⇒ os.Exit(1) 应当已经发生 ⇒ 退出码非零。
	os.Exit(0)
}

// cloudreveBackendAvailable 报告当前二进制是否**真的**带 cloudreve 后端。
//
// ★ 判据用「构造一个 backend 并看错误」而不是「看编译期常量」⇒
// 这样同一个测试在带 tag / 不带 tag 两种构建下都能给出正确结论。
func cloudreveBackendAvailable() bool {
	cfg := attachments.LoadStorageConfigFromEnv()
	backend, err := attachments.NewStorageBackendFromConfig(cfg)
	return err == nil && backend != nil
}

// TestInitAttachmentStorage_OSSValidationFails covers the scenario where
// the env is set to "oss" but validation fails (missing required fields).
// The boot path should fall back to filesystem.
func TestInitAttachmentStorage_OSSValidationFails(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	t.Setenv("LLM_GATEWAY_STORAGE_TYPE", "oss")
	// Intentionally NOT setting LLM_GATEWAY_OSS_ENDPOINT etc.
	// ValidateStorageConfig will fail with "OSS endpoint is required".

	storage, backendType := initAttachmentStorage("/tmp/foo")
	if backendType != "filesystem" {
		t.Errorf("backendType = %q, want filesystem on validation failure", backendType)
	}
	if storage == nil {
		t.Error("storage = nil; expected filesystem fallback after validation failure")
	}
}

// TestInitAttachmentStorage_S3ValidationFails mirrors the OSS test
// for the S3/MinIO type.
func TestInitAttachmentStorage_S3ValidationFails(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	t.Setenv("LLM_GATEWAY_STORAGE_TYPE", "s3")
	// Intentionally NOT setting LLM_GATEWAY_S3_*.

	storage, backendType := initAttachmentStorage("/tmp/foo")
	if backendType != "filesystem" {
		t.Errorf("backendType = %q, want filesystem on validation failure", backendType)
	}
	if storage == nil {
		t.Error("storage = nil; expected filesystem fallback after validation failure")
	}
}

// TestInitAttachmentStorage_MaxSizeAppliedFilesystem asserts that the
// filesystem path honors LLM_GATEWAY_ATTACHMENT_MAX_SIZE.
func TestInitAttachmentStorage_MaxSizeAppliedFilesystem(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	t.Setenv("LLM_GATEWAY_ATTACHMENT_MAX_SIZE", "5242880") // 5MiB

	storage, backendType := initAttachmentStorage(t.TempDir())
	if backendType != "filesystem" {
		t.Fatalf("backendType = %q", backendType)
	}
	if storage == nil {
		t.Fatal("storage = nil")
	}
	if storage.MaxSize != 5242880 {
		t.Errorf("MaxSize = %d, want 5242880", storage.MaxSize)
	}
}

// TestInitAttachmentStorage_BadMaxSizeIgnored asserts that a non-numeric
// LLM_GATEWAY_ATTACHMENT_MAX_SIZE is silently ignored (matches existing
// main.go behaviour for the local path).
func TestInitAttachmentStorage_BadMaxSizeIgnored(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	t.Setenv("LLM_GATEWAY_ATTACHMENT_MAX_SIZE", "notanumber")

	storage, _ := initAttachmentStorage(t.TempDir())
	if storage == nil {
		t.Fatal("storage = nil")
	}
	if storage.MaxSize != 20*1024*1024 {
		t.Errorf("MaxSize = %d, want default 20MB (DefaultMaxSize)", storage.MaxSize)
	}
}

// TestInitAttachmentStorage_DirCreationForFilesystem verifies that the
// filesystem path auto-creates the directory (matches original
// LocalStorageBackend semantics from NewStorage).
func TestInitAttachmentStorage_DirCreationForFilesystem(t *testing.T) {
	clearStorageEnv(t)
	defer restoreStorageEnv(t)

	parent := t.TempDir()
	nested := filepath.Join(parent, "a", "b", "c")

	storage, backendType := initAttachmentStorage(nested)
	if backendType != "filesystem" {
		t.Fatalf("backendType = %q", backendType)
	}
	if storage == nil {
		t.Fatal("storage = nil; expected filesystem backend to create nested dir")
	}
	if _, err := os.Stat(nested); err != nil {
		t.Errorf("nested dir not created: %v", err)
	}
}

// ---- env helpers ----

// storageEnvKeys is the set of env vars initAttachmentStorage reads.
// Clearing them gives us a deterministic baseline for each test.
var storageEnvKeys = []string{
	"LLM_GATEWAY_STORAGE_TYPE",
	"LLM_GATEWAY_ATTACHMENT_DIR",
	"LLM_GATEWAY_ATTACHMENT_MAX_SIZE",

	// Cloudreve
	"LLM_GATEWAY_CLOUDREVE_BASE_URL",
	"LLM_GATEWAY_CLOUDREVE_USERNAME",
	"LLM_GATEWAY_CLOUDREVE_PASSWORD",
	"LLM_GATEWAY_CLOUDREVE_REMOTE_PATH",
	"LLM_GATEWAY_CLOUDREVE_TIMEOUT_SEC",

	// OSS
	"LLM_GATEWAY_OSS_ENDPOINT",
	"LLM_GATEWAY_OSS_ACCESS_KEY_ID",
	"LLM_GATEWAY_OSS_ACCESS_KEY_SECRET",
	"LLM_GATEWAY_OSS_BUCKET",
	"LLM_GATEWAY_OSS_PREFIX",

	// S3 / MinIO
	"LLM_GATEWAY_S3_ENDPOINT",
	"LLM_GATEWAY_S3_REGION",
	"LLM_GATEWAY_S3_ACCESS_KEY_ID",
	"LLM_GATEWAY_S3_SECRET_ACCESS_KEY",
	"LLM_GATEWAY_S3_BUCKET",
	"LLM_GATEWAY_S3_PREFIX",
	"LLM_GATEWAY_S3_USE_SSL",
	"LLM_GATEWAY_S3_FORCE_PATH_STYLE",
}

// savedEnv mirrors storageEnvKeys so restoreStorageEnv can put them back
// after a test. Per-test scoping via t.Setenv would also work, but this
// pattern is needed because initAttachmentStorage reads env at call time,
// not at test entry, so we want a known-empty starting state.
var savedEnv = map[string]string{}

func clearStorageEnv(t *testing.T) {
	t.Helper()
	for _, k := range storageEnvKeys {
		savedEnv[k] = os.Getenv(k)
		os.Unsetenv(k)
	}
}

func restoreStorageEnv(t *testing.T) {
	t.Helper()
	for _, k := range storageEnvKeys {
		if v, ok := savedEnv[k]; ok {
			os.Setenv(k, v)
		} else {
			os.Unsetenv(k)
		}
	}
}

// TestIsLocalStorageType just ensures the alias table is what we documented.
func TestIsLocalStorageType(t *testing.T) {
	for _, pass := range []string{"filesystem", "local", "fs", "FILESYSTEM", "Local"} {
		if !isLocalStorageType(pass) {
			t.Errorf("isLocalStorageType(%q) = false, want true", pass)
		}
	}
	for _, fail := range []string{"oss", "s3", "cloudreve", "minio", ""} {
		if isLocalStorageType(fail) {
			t.Errorf("isLocalStorageType(%q) = true, want false", fail)
		}
	}
}

// TestIsAcceptableBackendType documents which opt-in types are recognized.
func TestIsAcceptableBackendType(t *testing.T) {
	for _, ok := range []string{"oss", "s3", "minio", "cloudreve"} {
		if !isAcceptableBackendType(ok) {
			t.Errorf("isAcceptableBackendType(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"", "filesystem", "local", "gcs", "azure", "FOO"} {
		if isAcceptableBackendType(no) {
			t.Errorf("isAcceptableBackendType(%q) = true, want false", no)
		}
	}
}

// TestMapBackendTag documents the env→build-tag mapping.
func TestMapBackendTag(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"oss", "oss"},
		{"s3", "s3"},
		{"minio", "s3"},
		{"cloudreve", "cloudreve_storage"},
		{"filesystem", ""},
		{"unknown", ""},
	}
	for _, tc := range tests {
		got := mapBackendTag(tc.in)
		// Trim "s3" → "s3" exactly; "oss" → "oss"; "cloudreve" → "cloudreve_storage"
		// Any mismatch is a regression on the error hint a user sees in logs.
		if !strings.Contains(got, tc.want) || (tc.want == "" && got != "") {
			// Allow exact empty match for unknown keys but the function is
			// meant to return "" for non-mapped inputs:
			if got != tc.want {
				t.Errorf("mapBackendTag(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	}
}
