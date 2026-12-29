package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuthenticateDirectAndExpireAutoRenew(t *testing.T) {
	var loginCount atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/xxl-job-admin/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		_ = r.ParseForm()
		user := r.FormValue("userName")
		pass := r.FormValue("password")
		remember := r.FormValue("ifRemember")
		if user != "alice" || pass != "S3cr3t!\"\\中文" || remember != "on" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":500,"msg":"账号或密码错误"}`))
			return
		}
		loginCount.Add(1)
		http.SetCookie(w, &http.Cookie{
			Name:     "XXL_JOB_LOGIN_IDENTITY",
			Value:    "fresh_token_123",
			Path:     "/xxl-job-admin",
			HttpOnly: true,
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"msg":null}`))
	})

	mux.HandleFunc("/xxl-job-admin/jobinfo/pageList", func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie("XXL_JOB_LOGIN_IDENTITY")
		if err != nil || ck.Value != "fresh_token_123" {
			http.Redirect(w, r, "/xxl-job-admin/toLogin", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"recordsTotal":1,"recordsFiltered":1,"data":[{"id":88,"jobGroup":2,"jobDesc":"demo-job","triggerStatus":1}]}`))
	})

	mux.HandleFunc("/xxl-job-admin/jobinfo/add", func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie("XXL_JOB_LOGIN_IDENTITY")
		if err != nil || ck.Value != "fresh_token_123" {
			http.Redirect(w, r, "/xxl-job-admin/toLogin", http.StatusFound)
			return
		}
		_ = r.ParseForm()
		if got := r.FormValue("author"); got != "爱丽丝" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":500,"msg":"unexpected author: ` + got + `"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"content":"99"}`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	baseURL := ts.URL + "/xxl-job-admin"

	// 1. 验证错误密码报错
	if _, err := authenticateDirect(baseURL, "alice", "wrong", 5*time.Second); err == nil {
		t.Fatalf("expected error on wrong password")
	}

	// 2. 验证正确密码拿到 Cookie
	ck, err := authenticateDirect(baseURL, "alice", "S3cr3t!\"\\中文", 5*time.Second)
	if err != nil {
		t.Fatalf("authenticateDirect failed: %v", err)
	}
	if !strings.Contains(ck, "XXL_JOB_LOGIN_IDENTITY=fresh_token_123") {
		t.Fatalf("unexpected cookie: %s", ck)
	}

	// 3. 验证旧 Cookie 过期（302 -> /toLogin）时自动重登续期、写回 config.json 并无缝重试成功
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.json")
	t.Setenv("XXL_TEST_RENEW_PASS", "S3cr3t!\"\\中文")

	initialCfg := &Config{
		Current: "test-env",
		Servers: map[string]*Server{
			"test-env": {
				Addr:        baseURL,
				Author:      "爱丽丝",
				Username:    "alice",
				PasswordEnv: "XXL_TEST_RENEW_PASS",
				Cookie:      "XXL_JOB_LOGIN_IDENTITY=expired_old_token",
				Mode:        "console",
			},
		},
	}
	if err := saveConfig(initialCfg, cfgFile); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	beforeLogins := loginCount.Load()
	g := &globals{config: cfgFile, server: "test-env", timeout: 5 * time.Second}
	client, err := g.client()
	if err != nil {
		t.Fatalf("g.client: %v", err)
	}

	page, err := client.listJobs(0, 10, 0, -1, "", "", "")
	if err != nil {
		t.Fatalf("listJobs with expired cookie should auto-renew, got err: %v", err)
	}
	if len(page.Data) != 1 || int(idField(page.Data[0])) != 88 {
		t.Fatalf("unexpected jobs data: %+v", page.Data)
	}
	if loginCount.Load() != beforeLogins+1 {
		t.Fatalf("expected exactly 1 auto-renew login, got delta=%d", loginCount.Load()-beforeLogins)
	}

	// 验证新 Cookie 已持久化写回磁盘 config.json，且未写入明文密码
	reloaded, _, err := loadConfig(cfgFile)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	srv := reloaded.Servers["test-env"]
	if srv.Cookie != "XXL_JOB_LOGIN_IDENTITY=fresh_token_123" {
		t.Fatalf("expected renewed cookie persisted to config.json, got %q", srv.Cookie)
	}
	if srv.Password != "" {
		t.Fatalf("expected plaintext password to remain empty, got %q", srv.Password)
	}

	// 4. 验证 job create 默认填充当前环境的 Author（"爱丽丝"）
	code := jobCreate(g, []string{"--group", "2", "--desc", "测试任务", "--cron", "0 0/5 * * * ?", "--handler", "demoHandler"})
	if code != exitOK {
		t.Fatalf("jobCreate expected exit 0, got %d", code)
	}
}

func TestSuggestedAuthorPriority(t *testing.T) {
	cfg := &Config{
		Current: "beta",
		Servers: map[string]*Server{
			"beta": {Addr: "http://example.com", Author: "张三"},
			"prod": {Addr: "http://example.org"},
		},
	}
	// 新环境或未设 Author 的环境优先带出已有环境的负责人
	if got := cfg.suggestedAuthor(cfg.Servers["prod"], "zhangsan"); got != "张三" {
		t.Fatalf("expected suggested author 张三, got %q", got)
	}
	// 当前环境已单独设置 Author 时优先用自己的
	cfg.Servers["prod"].Author = "李四"
	if got := cfg.suggestedAuthor(cfg.Servers["prod"], "zhangsan"); got != "李四" {
		t.Fatalf("expected suggested author 李四, got %q", got)
	}
	// 全空时回退登录账号
	emptyCfg := &Config{Servers: map[string]*Server{}}
	if got := emptyCfg.suggestedAuthor(&Server{}, "bob"); got != "bob" {
		t.Fatalf("expected fallback bob, got %q", got)
	}
}

func TestMacKeyringRoundTrip(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain test only")
	}
	testService := "xxl-cli-unit-test-tmp"
	testAccount := "profile:unit-test"
	t.Cleanup(func() {
		_ = keyringDeleteWithService(testService, testAccount)
	})

	complexPw := `P@ssw0rd! "quote" 'single' \slash $var 中文`
	if err := keyringSetWithService(testService, testAccount, "alice", complexPw); err != nil {
		t.Fatalf("keyringSetWithService failed: %v", err)
	}

	got, err := keyringGetWithService(testService, testAccount)
	if err != nil {
		t.Fatalf("keyringGetWithService failed: %v", err)
	}
	if got != complexPw {
		t.Fatalf("keyring roundtrip mismatch:\nwant: %q\ngot:  %q", complexPw, got)
	}

	// 测试覆盖更新
	updatedPw := "Updated#2026"
	if err := keyringSetWithService(testService, testAccount, "alice", updatedPw); err != nil {
		t.Fatalf("keyring update failed: %v", err)
	}
	got2, err := keyringGetWithService(testService, testAccount)
	if err != nil || got2 != updatedPw {
		t.Fatalf("keyring after update got=%q err=%v", got2, err)
	}

	// 测试删除后返回 errKeyringNotFound
	if err := keyringDeleteWithService(testService, testAccount); err != nil {
		t.Fatalf("keyringDeleteWithService failed: %v", err)
	}
	if _, err := keyringGetWithService(testService, testAccount); !errors.Is(err, errKeyringNotFound) {
		t.Fatalf("expected errKeyringNotFound after delete, got: %v", err)
	}
}

func TestResolveGitHubAssetAndMirrorFallback(t *testing.T) {
	payload := []byte("dummy-archive-bytes-for-sha256-check")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	// 模拟直连失败（502），镜像成功返回文件
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream timeout", http.StatusBadGateway)
	}))
	defer originSrv.Close()

	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer mirrorSrv.Close()

	origMirrors := defaultGitHubMirrors
	defaultGitHubMirrors = []string{mirrorSrv.URL}
	t.Cleanup(func() { defaultGitHubMirrors = origMirrors })

	wantFile := archiveName()
	rel := &ghRelease{
		TagName: "v0.2.0",
		Assets: []ghAsset{
			{
				Name:               wantFile,
				BrowserDownloadURL: originSrv.URL + "/" + wantFile,
				Digest:             "sha256:" + strings.ToUpper(hexSum),
			},
		},
	}

	dlURL, expectedHash, err := resolveGitHubAssetAndHash(rel, wantFile, "", true)
	if err != nil {
		t.Fatalf("resolveGitHubAssetAndHash: %v", err)
	}
	if expectedHash != hexSum {
		t.Fatalf("expected hash %s, got %s", hexSum, expectedHash)
	}

	data, err := downloadWithMirrorFallback(dlURL, "", true, 10<<20, 5*time.Second)
	if err != nil {
		t.Fatalf("downloadWithMirrorFallback failed: %v", err)
	}
	gotSum := sha256.Sum256(data)
	if hex.EncodeToString(gotSum[:]) != expectedHash {
		t.Fatalf("downloaded payload sha256 mismatch")
	}
}

func TestConfigFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode check only")
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := saveConfig(&Config{Current: "dev", Servers: map[string]*Server{"dev": {Addr: "http://127.0.0.1:8080"}}}, p); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600, got %o", perm)
	}
}
